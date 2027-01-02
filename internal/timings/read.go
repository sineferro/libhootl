// SPDX-License-Identifier: BSD-3-Clause

// Package timings turns what go test -json writes, and the jobs of a run of GitHub's Actions, into a tree of where the time
// went, and CPU profiles into a tree of where the CPU time went. It draws such a tree as a page.
package timings

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sineferro/libhootl/files/bounded"
)

// The limits on the input.
const (
	maxLine  = 1 << 20
	maxBytes = 2 << 30
	maxFiles = 10_000
	maxRuns  = 1 << 20
	maxName  = 1000
	maxJobs  = 16 << 20
)

type limits struct{ bytes, files, runs int }

// Input is a file of go test -json, or a directory with such files that end in .json or .jsonl, and the job that wrote them.
type Input struct{ Job, Path string }

type event struct {
	Time        time.Time
	Action      string
	Package     string
	Test        string
	Elapsed     float64
	Output      string
	FailedBuild string
}

type span struct{ from, to time.Time }

type test struct {
	work, measured, spans time.Duration
	runAt, since          time.Time // since is zero while it does not run
	paused                time.Time // zero while it does not wait
	waited                time.Duration
	open, parallel        bool
	failed, unfinished    bool
}

// pkgRun is one run of the tests of a package.
type pkgRun struct {
	job, name     string
	first, last   time.Time
	elapsed       time.Duration
	ended, cached bool
	noBuild       bool
	failed        bool
	tests         map[string]*test
	running       []span
	started       int // runs of tests
}

type builder struct {
	left     limits
	packages []*pkgRun
	notes    []string
}

// lines calls f with each line of r, without its end. A line longer than maxLine comes in parts, with long set.
func lines(r io.Reader, f func(part []byte, number int, long, end bool) error) error {
	b := bufio.NewReaderSize(r, maxLine+1)
	long := false
	for number := 1; ; {
		part, err := b.ReadSlice('\n')
		full := errors.Is(err, bufio.ErrBufferFull)
		long = long || full
		if len(part) > 0 {
			if err := f(part, number, long, !full); err != nil {
				return err
			}
		}
		switch {
		case err == nil:
			number, long = number+1, false
		case errors.Is(err, io.EOF):
			return nil
		case !full:
			return err
		}
	}
}

func (b *builder) read(job, path, shown string) error {
	f, err := bounded.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	open := map[string]*pkgRun{}
	bad, first := 0, 0
	err = lines(f, func(part []byte, number int, long, end bool) error {
		if b.left.bytes -= len(part); b.left.bytes < 0 {
			return errors.New("timings: the input is past the limit of bytes")
		}
		if long {
			if end {
				b.note("%s:%d: a line longer than %d bytes was left out", shown, number, maxLine)
			}
			return nil
		}
		if len(bytes.TrimSpace(part)) == 0 {
			return nil
		}
		var e event
		if json.Unmarshal(part, &e) != nil || e.Action == "" {
			if bad++; bad == 1 {
				first = number
			}
			return nil
		}
		if e.Package == "" { // what a build says
			return nil
		}
		return b.take(open, job, e)
	})
	switch {
	case bad == 1:
		b.note("%s:%d: not an event of go test -json", shown, first)
	case bad > 1:
		b.note("%s: %d lines are no events of go test -json, the first is line %d", shown, bad, first)
	}
	for _, name := range sortedKeys(open) {
		b.close(open[name])
	}
	return err
}

func (b *builder) take(open map[string]*pkgRun, job string, e event) error {
	name := clean(e.Package)
	p := open[name]
	if p == nil || e.Action == "start" {
		if p != nil {
			b.close(p)
		}
		if b.left.runs--; b.left.runs < 0 {
			return errors.New("timings: the input is past the limit of runs of tests")
		}
		p = &pkgRun{job: job, name: name, first: e.Time, last: e.Time, tests: map[string]*test{}}
		open[name] = p
		b.packages = append(b.packages, p)
	}
	if e.Time.After(p.last) {
		p.last = e.Time
	}
	if e.Test == "" {
		switch e.Action {
		case "output":
			p.cached = p.cached || strings.HasPrefix(e.Output, "ok ") && strings.Contains(e.Output, "\t(cached)")
		case "pass", "fail", "skip":
			p.ended, p.elapsed, p.noBuild = true, seconds(e.Elapsed), e.FailedBuild != ""
			p.failed = e.Action == "fail"
		}
		return nil
	}
	id := clean(e.Test)
	t := p.tests[id]
	if t == nil {
		if e.Action != "run" {
			return nil
		}
		t = &test{}
		p.tests[id] = t
	}
	switch e.Action {
	case "run", "cont":
		t.resume(e.Time)
		if e.Action == "run" {
			t.open, t.runAt, t.measured = true, e.Time, 0
		}
		// go test says cont also where only the output changes from one test to another.
		if t.open && t.since.IsZero() {
			if b.left.runs--; b.left.runs < 0 {
				return errors.New("timings: the input is past the limit of runs of tests")
			}
			t.since = e.Time
		}
	case "pause":
		t.parallel = true
		p.stop(t, e.Time)
		t.paused = e.Time
	case "pass", "fail", "skip":
		if t.open {
			t.resume(e.Time)
			p.stop(t, e.Time)
			t.open = false
			t.work += seconds(e.Elapsed)
			t.spans += max(0, e.Time.Sub(t.runAt))
			t.failed = t.failed || e.Action == "fail"
		}
	}
	return nil
}

func (t *test) resume(at time.Time) {
	if !t.paused.IsZero() && at.After(t.paused) {
		t.waited += at.Sub(t.paused)
	}
	t.paused = time.Time{}
}

func (p *pkgRun) stop(t *test, at time.Time) {
	if !t.since.IsZero() {
		if at.After(t.since) {
			t.measured += at.Sub(t.since)
			p.running = append(p.running, span{t.since, at})
		}
		t.since = time.Time{}
	}
}

// close gives the tests that have no end what they ran until the last that was heard of their package.
func (b *builder) close(p *pkgRun) {
	if p.noBuild {
		b.note("%s: did not build", p.name)
	}
	if p.cached {
		b.note("%s: cached, so its tests did not run", p.name)
		p.tests, p.running, p.elapsed = nil, nil, 0
		return
	}
	if !p.ended {
		b.note("%s: cut off, without an end", p.name)
		p.elapsed = max(0, p.last.Sub(p.first))
	}
	for _, name := range sortedKeys(p.tests) {
		t := p.tests[name]
		if !t.open {
			continue
		}
		b.note("%s: %s did not end", p.name, name)
		t.resume(p.last)
		p.stop(t, p.last)
		t.open, t.unfinished = false, true
		t.work += t.measured
		t.spans += max(0, p.last.Sub(t.runAt))
	}
}

func (b *builder) note(format string, args ...any) {
	b.notes = append(b.notes, fmt.Sprintf(format, args...))
}

// files returns the files of an input, in the order of their names: itself, or those below it with one of the extensions.
func files(path string, extensions ...string) (all []string, err error) {
	err = filepath.WalkDir(path, func(at string, d fs.DirEntry, err error) error {
		ext := filepath.Ext(at)
		if err == nil && !d.IsDir() && (at == path || d.Type().IsRegular() && slices.Contains(extensions, ext)) {
			all = append(all, at)
		}
		if len(all) > maxFiles {
			return errors.New("timings: the input is past the limit of files")
		}
		return err
	})
	return all, err
}

// clean keeps a name short, on one line and free of what separates the names of a stack.
func clean(name string) string {
	if len(name) > maxName {
		name = strings.ToValidUTF8(name[:maxName], "")
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == ';':
			return ':'
		case r < ' ' || r == 0x7f:
			return ' '
		}
		return r
	}, name)
}

// seconds is what go test tells as a time, which it has to two places.
func seconds(s float64) time.Duration {
	if !(s > 0 && s < 1e7) {
		return 0
	}
	return time.Duration(s * float64(time.Second)).Round(time.Millisecond)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
