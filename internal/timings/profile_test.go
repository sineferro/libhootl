// SPDX-License-Identifier: BSD-3-Clause

package timings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const rule = "-----------+-------------------------------------------------------\n"

// traces is what go tool pprof -traces -unit=ms prints for the samples, each a value and a stack with the innermost first.
func traces(samples ...string) string {
	text := "File: p.test\nType: cpu\nDuration: 1s, Total samples = 60ms\n"
	for _, s := range samples {
		f := strings.Split(s, " < ")
		value, leaf, _ := strings.Cut(f[0], " ")
		text += rule + strings.Repeat(" ", 10-len(value)) + value + "   " + leaf + "\n"
		for _, up := range f[1:] {
			text += "             " + up + "\n"
		}
	}
	return text + rule
}

func writeAll(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestProfile(t *testing.T) {
	dir := writeAll(t, map[string]string{
		"tests/net__wire.traces": traces("40ms runtime.memmove (inline) < p.read < testing.tRunner",
			"20ms p.read < testing.tRunner"),
		// A label of a sample stands before its value.
		"tests/redfish.traces": strings.Replace(traces("10ms p.a;b"), rule, rule+"       key:  value\n", 1),
		"tests/empty.traces":   traces(),
		"tests/other.json":     "not read",
		"bench.traces":         traces("1500ms p.bench"),
		"base.traces":          traces("90ms p.read < testing.tRunner", "10ms runtime.memmove"),
	})
	p, err := BuildProfile([]Input{{"tests", filepath.Join(dir, "tests")}, {"benchmarks", filepath.Join(dir, "bench.traces")}},
		filepath.Join(dir, "base.traces"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"benchmarks;bench;p.bench 1500",
		"tests;net/wire;testing.tRunner;p.read 20",
		"tests;net/wire;testing.tRunner;p.read;runtime.memmove 40",
		"tests;redfish;p.a:b 10",
	}
	if got := strings.Split(strings.TrimSpace(string(p.Folded())), "\n"); !slices.Equal(got, want) || len(p.Notes) != 0 {
		t.Errorf("folded %q, want %q; notes %q", got, want, p.Notes)
	}
	md := string(p.Markdown())
	for _, w := range []string{
		"## tests\n\nCPU time: 70 ms.",
		"| 57.1% | 40 ms | `runtime.memmove` |\n| 28.6% | 20 ms | `p.read` |\n| 14.3% | 10 ms | `p.a:b` |\n",
		"## benchmarks\n\nCPU time: 1500 ms.",
		// Only what grew is listed, by shares: p.read fell from 90 % to 29 %.
		"## Grew most in tests since the baseline\n\n| Points | Now | Before | Function |\n|---|---|---|---|\n" +
			"| 47.1 | 57.1% | 10.0% | `runtime.memmove` |\n| 14.3 | 14.3% | 0.0% | `p.a:b` |\n",
	} {
		if !strings.Contains(md, w) {
			t.Errorf("the summary lacks %q:\n%s", w, md)
		}
	}
	var got File
	if err := json.Unmarshal(p.JSON("c"), &got); err != nil {
		t.Fatal(err)
	}
	// What shrank is in the file too.
	last := got.Baseline.Functions[len(got.Baseline.Functions)-1]
	if got.Baseline.Run != "tests" || last != (Change{Name: "p.read", SharePercent: 28.571, BaselinePercent: 90}) {
		t.Errorf("the comparison is %+v", got.Baseline)
	}
}

func TestProfileWithout(t *testing.T) {
	for name, c := range map[string]struct {
		in, base string
		says     []string
		notes    string
	}{
		"samples":                 {traces(), "", []string{"No samples.", "No baseline to compare with."}, ""},
		"baseline":                {traces("10ms p.a"), "", []string{"No baseline to compare with."}, ""},
		"samples in the baseline": {traces("10ms p.a"), traces(), []string{"No baseline to compare with."}, ""},
		"the form of traces": {"mode: set\n", "", []string{"No samples."},
			"a.traces: not what go tool pprof -traces prints"},
		"a value in time": {traces("12kB p.a", "10ms p.b"), "", []string{"`p.b`"},
			"a.traces:5: not a sample with its time, as go tool pprof -traces -unit=ms prints it"},
	} {
		files := map[string]string{"a.traces": c.in}
		dir := writeAll(t, files)
		base := ""
		if c.base != "" {
			base = filepath.Join(writeAll(t, map[string]string{"b": c.base}), "b")
		}
		p, err := BuildProfile([]Input{{"tests", filepath.Join(dir, "a.traces")}}, base)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range c.says {
			if md := string(p.Markdown()); !strings.Contains(md, w) {
				t.Errorf("without %s: the summary lacks %q:\n%s", name, w, md)
			}
		}
		var got File
		if err := json.Unmarshal(p.JSON("c"), &got); err != nil {
			t.Fatal(err)
		}
		if compared := !strings.Contains(string(p.Markdown()), "No baseline"); (got.Baseline != nil) != compared {
			t.Errorf("without %s: the file compares %+v", name, got.Baseline)
		}
		if got := strings.Join(p.Notes, "\n"); got != c.notes {
			t.Errorf("without %s: notes %q, want %q", name, got, c.notes)
		}
	}
}

func TestProfileLimits(t *testing.T) {
	dir := writeAll(t, map[string]string{"a.traces": traces("10ms p.a", "10ms p.b"), "b.traces": traces()})
	for name, most := range map[string]limits{
		"bytes": {bytes: 100, files: 9, runs: 9},
		"files": {bytes: 1 << 20, files: 1, runs: 9},
		"runs":  {bytes: 1 << 20, files: 9, runs: 1},
	} {
		if _, err := profileWithin(most, []Input{{"tests", dir}}, ""); err == nil || !strings.Contains(err.Error(), "limit") {
			t.Errorf("past the limit of %s: %v", name, err)
		}
	}
	deep := "10ms leaf" + strings.Repeat(" < up", maxFrames+5)
	p, err := BuildProfile([]Input{{"tests", filepath.Join(writeAll(t, map[string]string{"d": traces(deep)}), "d")}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(p.Folded()), ";"); n != maxFrames+1 {
		t.Errorf("a deep stack has %d bars, want %d", n, maxFrames+1)
	}
}
