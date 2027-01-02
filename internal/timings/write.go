// SPDX-License-Identifier: BSD-3-Clause

package timings

import (
	"bytes"
	"cmp"
	"fmt"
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

// Package is the total of all runs of the tests of one package.
type Package struct {
	ImportPath     string  `json:"import_path"`
	WorkSeconds    float64 `json:"work_seconds"`
	ElapsedSeconds float64 `json:"elapsed_seconds"`
	WaitingSeconds float64 `json:"waiting_seconds"`
	Tests          int     `json:"tests"`
	Slowest        []Slow  `json:"slowest"`
}

// Slow is a test by its own time: that of its subtests is not in it.
type Slow struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
}

// Write puts folded.txt, totals.json and summary.md into dir. commit is what the tests ran on.
func (r *Report) Write(dir, commit string) error {
	return write(dir, map[string][]byte{"folded.txt": r.Folded(), "totals.json": r.JSON(commit), "summary.md": r.Markdown()})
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

func (r *Report) totals() []Package {
	all := []Package{}
	sorted := slowest(r.tests)
	for _, name := range sortedKeys(r.packages) {
		p := *r.packages[name]
		p.WorkSeconds, p.ElapsedSeconds = milli(p.WorkSeconds), milli(p.ElapsedSeconds)
		p.WaitingSeconds = milli(p.WaitingSeconds)
		for _, t := range sorted {
			if t.pkg == name && t.own > 0 && len(p.Slowest) < listedSlowest {
				p.Slowest = append(p.Slowest, Slow{t.name, t.own.Seconds()})
			}
		}
		all = append(all, p)
	}
	return all
}

// JSON returns the tree and the totals by package.
func (r *Report) JSON(commit string) []byte {
	return File{Version: versionTimings, Kind: kindTimings, Commit: commit, Tree: barred("all", r.root),
		Packages: r.totals(), Notes: r.Notes}.encoded()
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

	packages := r.totals()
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
