// SPDX-License-Identifier: BSD-3-Clause

package timings

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sineferro/libhootl/files/bounded"
)

const maxFrames = 512 // of one stack, past which its outermost calls are left out

// How many functions a summary lists: those with the most time of their own, and those that grew most.
const (
	listedFunctions = 20
	listedGrown     = 10
)

// Profile is where the CPU time of profiles went.
type Profile struct {
	// Notes are what of the input was left out.
	Notes []string

	root  *node
	names []string // of the inputs, in their order
	// The time of each function itself, without what it called, by the name of the input.
	flat     map[string]map[string]time.Duration
	baseline map[string]time.Duration
}

// BuildProfile reads what go tool pprof -traces -unit=ms prints for CPU profiles. A file of an input is the profile of one
// package, named after it, with __ for each slash; in a directory the files that end in .traces are read. baseline is such a
// file of an earlier profile, which the first input is compared with, or "".
func BuildProfile(inputs []Input, baseline string) (*Profile, error) {
	return profileWithin(limits{bytes: maxBytes, files: maxFiles, runs: maxRuns}, inputs, baseline)
}

func profileWithin(most limits, inputs []Input, baseline string) (*Profile, error) {
	b := &builder{left: most} // its runs are the samples here
	p := &Profile{root: &node{kind: "all"}, flat: map[string]map[string]time.Duration{}}
	for _, in := range inputs {
		all, err := files(in.Path, ".traces")
		if err != nil {
			return nil, err
		}
		name := clean(in.Job)
		if p.flat[name] == nil {
			p.names, p.flat[name] = append(p.names, name), map[string]time.Duration{}
		}
		for _, path := range all {
			pkg := strings.ReplaceAll(strings.TrimSuffix(filepath.Base(path), ".traces"), "__", "/")
			under := p.root.child(name, "run").child(clean(pkg), "package")
			err := b.traces(path, func(value time.Duration, stack []string) {
				n := under
				for _, f := range slices.Backward(stack) {
					n = n.child(f, "function")
				}
				n.own += value
				p.flat[name][stack[0]] += value
			})
			if err != nil {
				return nil, err
			}
		}
	}
	if baseline != "" {
		p.baseline = map[string]time.Duration{}
		err := b.traces(baseline, func(value time.Duration, stack []string) { p.baseline[stack[0]] += value })
		if err != nil {
			return nil, err
		}
	}
	p.Notes = b.notes
	return p, nil
}

// traces calls sample with each sample of a file, its stack with the innermost call first.
func (b *builder) traces(path string, sample func(time.Duration, []string)) error {
	if b.left.files--; b.left.files < 0 {
		return errors.New("timings: the input is past the limit of files")
	}
	f, err := bounded.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var value time.Duration
	var stack []string
	ruled, skip, bad := false, false, false
	take := func() error {
		if len(stack) > 0 {
			if b.left.runs--; b.left.runs < 0 {
				return errors.New("timings: the input is past the limit of samples")
			}
			sample(value, stack)
		}
		stack, skip = stack[:0], false
		return nil
	}
	err = lines(f, func(part []byte, number int, long, _ bool) error {
		if b.left.bytes -= len(part); b.left.bytes < 0 {
			return errors.New("timings: the input is past the limit of bytes")
		}
		text := string(bytes.TrimSpace(part))
		switch {
		case strings.HasPrefix(text, "-----------+"):
			ruled = true
			return take()
		case !ruled || long || skip || text == "":
			return nil
		}
		if len(stack) == 0 {
			first, rest, _ := strings.Cut(text, " ")
			if strings.HasSuffix(first, ":") { // a label of the sample
				return nil
			}
			d, err := time.ParseDuration(first)
			if err != nil || d <= 0 || strings.TrimSpace(rest) == "" {
				if !bad {
					b.note("%s:%d: not a sample with its time, as go tool pprof -traces -unit=ms prints it",
						filepath.Base(path), number)
				}
				skip, bad = true, true
				return nil
			}
			value, text = d, strings.TrimSpace(rest)
		}
		if len(stack) < maxFrames {
			stack = append(stack, clean(strings.TrimSuffix(text, " (inline)")))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !ruled {
		b.note("%s: not what go tool pprof -traces prints", filepath.Base(path))
	}
	return take()
}

// Write puts folded.txt, profile.json and summary.md into dir. commit is what was profiled.
func (p *Profile) Write(dir, commit string) error {
	return write(dir, map[string][]byte{"folded.txt": p.Folded(), "profile.json": p.JSON(commit), "summary.md": p.Markdown()})
}

// JSON returns the stacks as a tree, and the comparison with the baseline.
func (p *Profile) JSON(commit string) []byte {
	compared := p.compared()
	if compared != nil {
		for i := range compared.Functions {
			c := &compared.Functions[i]
			c.SharePercent, c.BaselinePercent = milli(c.SharePercent), milli(c.BaselinePercent)
		}
	}
	return File{Version: versionProfile, Kind: kindProfile, Commit: commit, Tree: barred("all", p.root),
		Baseline: compared, Notes: p.Notes}.encoded()
}

// Folded returns the tree as folded stacks with their milliseconds.
func (p *Profile) Folded() []byte { return foldedOf(p.root) }

func total(flat map[string]time.Duration) (all time.Duration) {
	for _, d := range flat {
		all += d
	}
	return all
}

func percent(part, all time.Duration) float64 { return 100 * float64(part) / float64(all) }

// Markdown returns a summary, for the page of a run.
func (p *Profile) Markdown() []byte {
	var b bytes.Buffer
	b.WriteString("# CPU profile\n")
	for _, name := range p.names {
		flat := p.flat[name]
		all := total(flat)
		fmt.Fprintf(&b, "\n## %s\n\n", name)
		if all == 0 {
			b.WriteString("No samples.\n")
			continue
		}
		fmt.Fprintf(&b, "CPU time: %d ms. The functions with the most time of their own:\n\n", all.Milliseconds())
		b.WriteString("| Share | CPU time | Function |\n|---|---|---|\n")
		sorted := slices.SortedFunc(maps.Keys(flat), func(x, y string) int {
			return cmp.Or(cmp.Compare(flat[y], flat[x]), cmp.Compare(x, y))
		})
		for _, f := range sorted[:min(listedFunctions, len(sorted))] {
			fmt.Fprintf(&b, "| %.1f%% | %d ms | %s |\n", percent(flat[f], all), flat[f].Milliseconds(), code(f))
		}
	}
	p.grown(&b)
	noted(&b, p.Notes)
	return b.Bytes()
}

// compared is nil without a baseline. Shares of the first input are compared, as runners differ in speed.
func (p *Profile) compared() *Comparison {
	name := ""
	if len(p.names) > 0 {
		name = p.names[0]
	}
	now := p.flat[name]
	all, before := total(now), total(p.baseline)
	if all == 0 || before == 0 {
		return nil
	}
	var changes []Change
	add := func(f string) {
		changes = append(changes, Change{f, percent(now[f], all), percent(p.baseline[f], before)})
	}
	for f := range now {
		add(f)
	}
	for f := range p.baseline {
		if _, known := now[f]; !known {
			add(f)
		}
	}
	grew := func(c Change) float64 { return c.SharePercent - c.BaselinePercent }
	slices.SortFunc(changes, func(x, y Change) int { return cmp.Or(cmp.Compare(grew(y), grew(x)), cmp.Compare(x.Name, y.Name)) })
	return &Comparison{Run: name, Functions: changes}
}

func (p *Profile) grown(b *bytes.Buffer) {
	compared := p.compared()
	if compared == nil {
		b.WriteString("\nNo baseline to compare with.\n")
		return
	}
	fmt.Fprintf(b, "\n## Grew most in %s since the baseline\n\n| Points | Now | Before | Function |\n|---|---|---|---|\n",
		compared.Run)
	for _, c := range compared.Functions[:min(listedGrown, len(compared.Functions))] {
		if c.SharePercent > c.BaselinePercent {
			fmt.Fprintf(b, "| %.1f | %.1f%% | %.1f%% | %s |\n", c.SharePercent-c.BaselinePercent, c.SharePercent,
				c.BaselinePercent, code(c.Name))
		}
	}
}

// write puts the files into dir.
func write(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), text, 0o644); err != nil { //nolint:gosec // to be read by all
			return err
		}
	}
	return nil
}
