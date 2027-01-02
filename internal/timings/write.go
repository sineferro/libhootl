// SPDX-License-Identifier: BSD-3-Clause

package timings

import (
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// How much the summary and the totals list.
const (
	listedTests    = 20
	listedPackages = 15
	listedFailed   = 50
	listedNotes    = 30
	listedSlowest  = 5
	long           = 30 * time.Second
)

// Totals is the form of totals.json.
type Totals struct {
	Version  int       `json:"version"`
	Packages []Package `json:"packages"`
}

// Package is the total of all runs of the tests of one package.
type Package struct {
	ImportPath     string  `json:"import_path"`
	WorkSeconds    float64 `json:"work_seconds"`
	ElapsedSeconds float64 `json:"elapsed_seconds"`
	Tests          int     `json:"tests"`
	Slowest        []Slow  `json:"slowest"`
}

// Slow is a test by its own time: that of its subtests is not in it.
type Slow struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
}

// Write puts folded.txt, flamegraph.html, totals.json and summary.md into dir.
func (r *Report) Write(dir string) error {
	return write(dir, map[string][]byte{
		"folded.txt": r.Folded(), "flamegraph.html": r.HTML(), "totals.json": r.JSON(), "summary.md": r.Markdown(),
	})
}

// Folded returns the tree as folded stacks with their milliseconds, as flame graph tools read them.
func (r *Report) Folded() []byte { return foldedOf(r.root) }

func foldedOf(root *node) []byte {
	var b bytes.Buffer
	var walk func(n *node, stack string)
	walk = func(n *node, stack string) {
		if own := n.own.Milliseconds(); own > 0 && stack != "" {
			fmt.Fprintf(&b, "%s %d\n", stack, own)
		}
		for _, name := range sortedKeys(n.kids) {
			below := name
			if stack != "" {
				below = stack + ";" + name
			}
			walk(n.kids[name], below)
		}
	}
	walk(root, "")
	return b.Bytes()
}

//go:embed page.html
var page string

// frame is a bar of the page: its name, width and elapsed time in milliseconds, and the bars on it.
type frame struct {
	N string   `json:"n"`
	V int64    `json:"v"`
	E int64    `json:"e,omitempty"`
	C []*frame `json:"c,omitempty"`
}

func framed(name string, n *node) *frame {
	f := &frame{N: name, V: n.width(), E: n.elapsed.Milliseconds()}
	for _, k := range sortedKeys(n.kids) {
		if c := framed(k, n.kids[k]); c.V > 0 {
			f.C = append(f.C, c)
		}
	}
	return f
}

// HTML returns a page that draws the tree and needs nothing else.
func (r *Report) HTML() []byte {
	return draw(words{
		Title: "Test timings",
		About: "Widths are <strong>work</strong>, not elapsed time: a bar is the sum of the bars below it and its own rest, " +
			"and tests that run beside each other are each counted. Elapsed time is told for jobs, steps and packages.",
		Of: "work",
	}, r.root, r.Notes)
}

// words are what the page says of its bars. About is HTML.
type words struct{ Title, About, Of string }

func draw(w words, root *node, notes []string) []byte {
	// Marshal escapes the signs that could end the script around it.
	data, _ := json.Marshal(struct {
		Tree  *frame   `json:"tree"`
		Notes []string `json:"notes"`
		Of    string   `json:"of"`
	}{framed("all", root), notes, w.Of})
	fill := strings.NewReplacer("<!--title-->", w.Title, "<!--about-->", w.About, "null/*data*/", string(data))
	return []byte(fill.Replace(page))
}

func (r *Report) totals() Totals {
	all := Totals{Version: 1, Packages: []Package{}}
	sorted := slowest(r.tests)
	for _, name := range sortedKeys(r.packages) {
		p := *r.packages[name]
		p.WorkSeconds, p.ElapsedSeconds = milli(p.WorkSeconds), milli(p.ElapsedSeconds)
		for _, t := range sorted {
			if t.pkg == name && t.own > 0 && len(p.Slowest) < listedSlowest {
				p.Slowest = append(p.Slowest, Slow{t.name, t.own.Seconds()})
			}
		}
		all.Packages = append(all.Packages, p)
	}
	return all
}

func milli(s float64) float64 { return math.Round(s*1000) / 1000 }

// JSON returns the totals by package.
func (r *Report) JSON() []byte {
	text, _ := json.MarshalIndent(r.totals(), "", "  ")
	return append(text, '\n')
}

// code is a name as a cell of a table of Markdown.
func code(s string) string {
	return "`" + strings.NewReplacer("`", "'", "|", `\|`).Replace(s) + "`"
}

func table(b *bytes.Buffer, title string, columns []string, rows [][]string, most int) {
	fmt.Fprintf(b, "\n## %s\n\n", title)
	if len(rows) == 0 {
		b.WriteString("None.\n")
		return
	}
	fmt.Fprintf(b, "| %s |\n|%s\n", strings.Join(columns, " | "), strings.Repeat("---|", len(columns)))
	for _, row := range rows[:min(most, len(rows))] {
		fmt.Fprintf(b, "| %s |\n", strings.Join(row, " | "))
	}
	if len(rows) > most {
		fmt.Fprintf(b, "\nAnd %d more.\n", len(rows)-most)
	}
}

// testRows have the time, the job if jobs are known, the package and the test.
func (r *Report) testRows(tests []measured, keep func(measured) bool) (columns []string, rows [][]string) {
	columns = []string{"Own time", "Package", "Test"}
	if r.withJobs {
		columns = slices.Insert(columns, 1, "Job")
	}
	for _, t := range tests {
		if !keep(t) {
			continue
		}
		row := []string{fmt.Sprintf("%.1f s", t.own.Seconds()), code(t.pkg), code(t.name)}
		if r.withJobs {
			row = slices.Insert(row, 1, t.job)
		}
		rows = append(rows, row)
	}
	return columns, rows
}

// Markdown returns a summary, for the page of a run.
func (r *Report) Markdown() []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "# Test timings\n\nWork: %.1f s. It is the sum of what ran, and tests, packages and jobs run beside "+
		"each other, so it is more than the time that passed.\n", float64(r.root.width())/1000)
	if r.withJobs {
		var rows [][]string
		for _, j := range r.jobs {
			elapsed := "not ended"
			if !j.Completed.IsZero() {
				elapsed = j.elapsed().Round(time.Second).String()
			}
			rows = append(rows, []string{strings.ReplaceAll(j.Name, "|", `\|`), elapsed})
		}
		table(&b, "Jobs", []string{"Job", "Elapsed"}, rows, len(rows))
	}
	sorted := slowest(r.tests)
	columns, rows := r.testRows(sorted, func(t measured) bool { return t.failed || t.unfinished })
	table(&b, "Failed tests and tests without an end", columns, rows, listedFailed)

	packages := r.totals().Packages
	slices.SortStableFunc(packages, func(a, b Package) int { return cmp.Compare(b.WorkSeconds, a.WorkSeconds) })
	var of [][]string
	for _, p := range packages {
		of = append(of, []string{code(p.ImportPath), fmt.Sprintf("%.1f s", p.WorkSeconds),
			fmt.Sprintf("%.1f s", p.ElapsedSeconds), fmt.Sprint(p.Tests)})
	}
	table(&b, "Slowest packages", []string{"Package", "Work", "Elapsed", "Tests"}, of[:min(listedPackages, len(of))],
		listedPackages)

	columns, rows = r.testRows(sorted, func(t measured) bool { return t.own > 0 })
	table(&b, "Slowest tests", columns, rows[:min(listedTests, len(rows))], listedTests)

	columns, rows = r.testRows(sorted, func(t measured) bool { return t.leaf && t.total > long })
	table(&b, "Tests over 30 s without subtests", columns, rows, listedTests)

	noted(&b, r.Notes)
	return b.Bytes()
}

func noted(b *bytes.Buffer, notes []string) {
	if len(notes) == 0 {
		return
	}
	b.WriteString("\n## Notes\n\n")
	for _, n := range notes[:min(listedNotes, len(notes))] {
		fmt.Fprintf(b, "- %s\n", code(n))
	}
	if more := len(notes) - listedNotes; more > 0 {
		fmt.Fprintf(b, "- and %d more\n", more)
	}
}
