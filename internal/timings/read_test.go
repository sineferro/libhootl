// SPDX-License-Identifier: BSD-3-Clause

package timings

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// stream writes events as go test -json does. A step of the text is "T action package [test [elapsed]]", or
// "T output package test|- text", where T is the seconds after the start.
func stream(steps ...string) string {
	var b strings.Builder
	for _, step := range steps {
		f := strings.SplitN(step, " ", 5)
		at, err := time.ParseDuration(f[0] + "s")
		if err != nil {
			panic(err)
		}
		e := map[string]any{"Time": start.Add(at), "Action": f[1], "Package": f[2]}
		if len(f) > 3 && f[3] != "-" {
			e["Test"] = f[3]
		}
		if len(f) > 4 {
			if f[1] == "output" {
				e["Output"] = f[4] + "\n"
			} else {
				var s float64
				if _, err := fmt.Sscan(f[4], &s); err != nil {
					panic(err)
				}
				e["Elapsed"] = s
			}
		}
		line, err := json.Marshal(e)
		if err != nil {
			panic(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.String()
}

var start = time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

// build reads each text as one file of the job of its name.
func build(t *testing.T, jobs string, files ...[2]string) *Report {
	t.Helper()
	dir := t.TempDir()
	var inputs []Input
	for i, f := range files {
		path := filepath.Join(dir, fmt.Sprintf("%d.json", i))
		if err := os.WriteFile(path, []byte(f[1]), 0o600); err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, Input{Job: f[0], Path: path})
	}
	if jobs != "" {
		path := filepath.Join(dir, "jobs")
		if err := os.WriteFile(path, []byte(jobs), 0o600); err != nil {
			t.Fatal(err)
		}
		jobs = path
	}
	r, err := Build(inputs, jobs)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func folded(r *Report) []string {
	return strings.Split(strings.TrimSuffix(string(r.Folded()), "\n"), "\n")
}

func TestTheTree(t *testing.T) {
	const outside = "p;(outside tests: start-up, TestMain) "
	for name, c := range map[string]struct {
		in    string
		want  []string
		notes string
	}{
		"a test and the time outside it": {
			in:   stream("0 start p", "1 run p TestA", "3 pass p TestA 2", "4 pass p - 4"),
			want: []string{outside + "2000", "p;TestA 2000"},
		},
		"parallel tests overlap, and their widths are work": {
			in: stream("0 start p", "0 run p TestA", "0 pause p TestA", "0 run p TestB", "0 pause p TestB",
				"1 cont p TestA", "1 cont p TestB", "4 pass p TestA 3", "5 pass p TestB 4", "5 pass p - 5"),
			want: []string{outside + "1000", "p;TestA 3000", "p;TestB 4000"},
		},
		"a parent has its own rest beside its subtests": {
			in: stream("0 start p", "0 run p TestA", "1 run p TestA/one", "3 pass p TestA/one 2", "3 run p TestA/two",
				"4 pass p TestA/two 1", "6 pass p TestA 6", "6 pass p - 6"),
			want: []string{"p;TestA 3000", "p;TestA;one 2000", "p;TestA;two 1000"},
		},
		"a parent of parallel subtests is as wide as their work": {
			// What go tells of the parent is without the time that it waited for them.
			in: stream("0 start p", "0 run p TestA", "0 run p TestA/one", "0 pause p TestA/one", "0 run p TestA/two",
				"0 pause p TestA/two", "1 cont p TestA/one", "1 cont p TestA/two", "3 pass p TestA/one 2",
				"4 pass p TestA/two 3", "4 pass p TestA 1", "4 pass p - 4"),
			want: []string{"p;TestA 1000", "p;TestA;one 2000", "p;TestA;two 3000"},
		},
		"a subtest that waits for its parallel subtests": {
			in: stream("0 start p", "0 run p TestA", "0 run p TestA/s", "0 run p TestA/s/x", "0 pause p TestA/s/x",
				"0 run p TestA/s/y", "0 pause p TestA/s/y", "1 cont p TestA/s/x", "1 cont p TestA/s/y", "3 pass p TestA/s/x 2",
				"4 pass p TestA/s/y 3", "4 pass p TestA/s 1", "4 pass p TestA 4", "4 pass p - 4"),
			want: []string{"p;TestA;s 1000", "p;TestA;s;x 2000", "p;TestA;s;y 3000"},
		},
		"go says cont also where only the output changes": {
			in:    stream("0 start p", "0 run p TestA", "2 cont p TestA", "5 fail p - 5"),
			want:  []string{"p;TestA 5000"},
			notes: "p: TestA did not end",
		},
		"a subtest of a subtest, and a slash that is no level": {
			in: stream("0 start p", "0 run p TestA", "0 run p TestA/a/b", "0 run p TestA/a/b/c", "2 pass p TestA/a/b/c 2",
				"2 pass p TestA/a/b 2", "2 pass p TestA 2", "2 pass p - 2"),
			want: []string{"p;TestA;a/b;c 2000"},
		},
		"a test that runs twice": {
			in: stream("0 start p", "0 run p TestA", "1 pass p TestA 1", "1 run p TestA", "3 pass p TestA 2",
				"3 pass p - 3"),
			want: []string{"p;TestA 3000"},
		},
		"a panic leaves tests without an end, without the time that they were paused": {
			in: stream("0 start p", "0 run p TestA", "0 pause p TestA", "0 run p TestB", "3 cont p TestA",
				"5 output p TestA panic: boom", "5 fail p - 5"),
			want:  []string{"p;TestA 2000", "p;TestB 5000"},
			notes: "p: TestA did not end\np: TestB did not end",
		},
		"output that is cut off": {
			in:    stream("0 start p", "0 run p TestA", "2 output p TestA still") + `{"Time":"2026-`,
			want:  []string{"p;TestA 2000"},
			notes: "0.json:4: not an event of go test -json\np: cut off, without an end\np: TestA did not end",
		},
		"bad lines and a name with the separator": {
			in: "go: downloading\n" + stream("0 start p", "0 run p Test;A", "1 pass p Test;A 1", "1 pass p - 1") +
				"[1]\n{}\n",
			want:  []string{"p;Test:A 1000"},
			notes: "0.json: 3 lines are no events of go test -json, the first is line 1",
		},
		"a line that is too long": {
			in: strings.Repeat("x", maxLine+1) + "\n" + stream("0 start p", "0 run p TestA", "1 pass p TestA 1",
				"1 pass p - 1"),
			want:  []string{"p;TestA 1000"},
			notes: "0.json:1: a line longer than 1048576 bytes was left out",
		},
		"a cached package did no work": {
			in: stream("0 start p", "0 run p TestA", "0 pass p TestA 9", "0 output p - ok  \tp\t(cached)", "0 pass p - 0",
				"0 start q", "0 run q TestB", "1 pass q TestB 1", "1 pass q - 1"),
			want:  []string{"q;TestB 1000"},
			notes: "p: cached, so its tests did not run",
		},
		"a package that did not build": {
			in: stream("0 start p") + `{"Action":"build-output","ImportPath":"p","Output":"x\n"}` + "\n" +
				`{"Action":"fail","Package":"p","Elapsed":0,"FailedBuild":"p"}` + "\n",
			want:  []string{""},
			notes: "p: did not build",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := build(t, "", [2]string{"j", c.in})
			if got := folded(r); !slices.Equal(got, c.want) {
				t.Errorf("stacks:\n%q\nwant\n%q", got, c.want)
			}
			if got := strings.Join(r.Notes, "\n"); got != c.notes {
				t.Errorf("notes:\n%s\nwant\n%s", got, c.notes)
			}
		})
	}
}

const jobsOfARun = `{"total_count":2,"jobs":[{"name":"unit / tests","workflow_name":"ci","started_at":"2026-05-01T09:59:00Z",
"completed_at":"2026-05-01T10:02:00Z","steps":[
{"name":"set up","started_at":"2026-05-01T09:59:00Z","completed_at":"2026-05-01T10:00:00Z"},
{"name":"make test","started_at":"2026-05-01T10:00:00Z","completed_at":"2026-05-01T10:01:40Z"},
{"name":"skipped","started_at":null,"completed_at":null}]}]}
{"jobs":[{"name":"unit / race","workflow_name":"ci","started_at":"2026-05-01T10:00:00Z","completed_at":"2026-05-01T10:01:00Z",
"steps":[{"name":"make race","started_at":"2026-05-01T10:00:00Z","completed_at":"2026-05-01T10:01:00Z"}]},
{"name":"ci","workflow_name":"ci","started_at":"2026-05-01T10:02:00Z","completed_at":null,"steps":[]}]}`

func TestSeveralJobs(t *testing.T) {
	test := stream("5 start p", "5 run p TestSlow", "65 pass p TestSlow 60", "65 pass p - 60")
	race := stream("1 start p", "1 run p TestSlow", "11 pass p TestSlow 10", "11 pass p - 10")
	r := build(t, jobsOfARun, [2]string{"unit-tests", test}, [2]string{"unit-race", race},
		[2]string{"other", stream("0 start q", "0 run q TestQ", "1 pass q TestQ 1", "1 pass q - 1")})
	want := []string{
		"ci;other;q;TestQ 1000",
		"ci;unit / race;make race;(outside packages: build, set-up) 50000",
		"ci;unit / race;make race;p;TestSlow 10000",
		"ci;unit / tests;(between steps) 20000",
		"ci;unit / tests;make test;(outside packages: build, set-up) 40000",
		"ci;unit / tests;make test;p;TestSlow 60000",
		"ci;unit / tests;set up 60000",
	}
	if got := folded(r); !slices.Equal(got, want) {
		t.Errorf("stacks:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := strings.Join(r.Notes, "\n"); got != "other: no job of the run has this name" {
		t.Errorf("notes: %s", got)
	}
	// The planted slow test is the widest bar below a step.
	s := string(r.Markdown())
	for _, part := range []string{"| unit / tests | 3m0s |", "| 60.0 s | unit / tests | `p` | `TestSlow` |"} {
		if !strings.Contains(s, part) {
			t.Errorf("the summary lacks %q:\n%s", part, s)
		}
	}
}

func TestTheTotals(t *testing.T) {
	one := stream("0 start p", "0 run p TestA", "0 run p TestA/x", "40 pass p TestA/x 40", "40 pass p TestA 40",
		"40 run p TestB", "71 fail p TestB 31", "71 run p TestC", "71 run p TestC/y",
		"71 fail p TestC/y 0", "71 fail p TestC 0", "72 fail p - 72")
	r := build(t, "", [2]string{"a", one}, [2]string{"b", one})
	var got File
	if err := json.Unmarshal(r.JSON("c"), &got); err != nil {
		t.Fatal(err)
	}
	want := []Package{{ImportPath: "p", WorkSeconds: 144, ElapsedSeconds: 144, Tests: 10,
		Slowest: []Slow{{"TestA/x", 40}, {"TestA/x", 40}, {"TestB", 31}, {"TestB", 31}}}}
	if g, w := fmt.Sprintf("%+v", got.Packages), fmt.Sprintf("%+v", want); g != w {
		t.Errorf("totals:\n%s\nwant\n%s", g, w)
	}
	s := string(r.Markdown())
	_, long, _ := strings.Cut(s, "without subtests")
	for _, part := range []string{"`TestA/x`", "`TestB`"} {
		if !strings.Contains(long, part) {
			t.Errorf("the long tests lack %s:\n%s", part, long)
		}
	}
	if strings.Contains(long, "`TestA`") {
		t.Errorf("a test with subtests is among the long tests without:\n%s", long)
	}
	_, failed, _ := strings.Cut(s, "## Failed")
	failed, _, _ = strings.Cut(failed, "## Slowest packages")
	has := func(name string) bool { return strings.Contains(failed, name) }
	if !has("`TestB`") || !has("`TestC/y`") || has("`TestC`") || has("`TestA") {
		t.Errorf("failed tests:\n%s", failed)
	}
}

// written returns the names and texts of the files of a directory.
func written(t *testing.T, dir string) map[string]string {
	t.Helper()
	all, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{}
	for _, f := range all {
		text, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil || len(text) == 0 {
			t.Errorf("%s: empty: %v", f.Name(), err)
		}
		texts[f.Name()] = string(text)
	}
	return texts
}

// What is written is data: no page is among the files.
func TestWhatIsWritten(t *testing.T) {
	in := stream("0 start p", "0 run p TestA", "1 pass p TestA 1", "1 pass p - 2")
	var dirs []map[string]string
	for range 2 {
		dir := t.TempDir()
		if err := build(t, "", [2]string{"j", in}).Write(dir, "c"); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, written(t, dir))
	}
	want := []string{"folded.txt", "summary.md", "totals.json"}
	if got := slices.Sorted(maps.Keys(dirs[0])); !slices.Equal(got, want) || !maps.Equal(dirs[0], dirs[1]) {
		t.Errorf("written %q, want %q, the same twice", got, want)
	}
}

// Waiting is the time that a test stood paused, and no part of its work.
func TestWaiting(t *testing.T) {
	r := build(t, "", [2]string{"j", stream("0 start p", "0 run p TestA", "0 pause p TestA", "0 run p TestB",
		"0 pause p TestB", "2 cont p TestA", "3 cont p TestA", "3 pass p TestA 1", "5 fail p - 5")})
	var got File
	if err := json.Unmarshal(r.JSON("c"), &got); err != nil {
		t.Fatal(err)
	}
	var waits []string
	for _, b := range got.Tree.Children[0].Children {
		waits = append(waits, fmt.Sprint(b.Name, " ", b.Waiting, " ", b.Seconds))
	}
	// TestB never went on: it waited until the end, and did nothing.
	want := []string{"(outside tests: start-up, TestMain) 0 4", "TestA 2 1", "TestB 5 0"}
	if !slices.Equal(waits, want) || got.Packages[0].WaitingSeconds != 7 {
		t.Errorf("waiting and seconds %q, want %q; of the package %v", waits, want, got.Packages[0].WaitingSeconds)
	}
}

func TestDirectoriesAndLimits(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"deep/a.json":  stream("0 start p", "0 run p TestA", "1 pass p TestA 1", "1 pass p - 1"),
		"deep/a.txt":   "not read",
		"b.jsonl":      stream("0 start q", "0 run q TestB", "1 pass q TestB 1", "1 pass q - 1"),
		"deep/c.JSON5": "not read",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Build([]Input{{Job: "j", Path: dir}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := folded(r), []string{"p;TestA 1000", "q;TestB 1000"}; !slices.Equal(got, want) || len(r.Notes) != 0 {
		t.Errorf("stacks %q, notes %q", got, r.Notes)
	}
	for name, most := range map[string]limits{
		"bytes": {bytes: 10, files: 10, runs: 10},
		"files": {bytes: 1 << 20, files: 1, runs: 10},
		"runs":  {bytes: 1 << 20, files: 10, runs: 1},
	} {
		if _, err := buildWithin(most, []Input{{Job: "j", Path: dir}}, ""); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("past the limit of %s: %v", name, err)
		}
	}
	for name, jobs := range map[string]string{"cut": `{"jobs":[`, "other": `[]`} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(jobs), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Build(nil, path); err == nil {
			t.Errorf("a jobs file that is %s is taken", name)
		}
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte(stream("0 start p", "0 run p TestA", "0 run p TestA/b", "0 pause p TestA/b", "1 cont p TestA/b",
		"1 output p - ok  \tp\t(cached)", "2 pass p TestA 1", "2 fail p - 2")))
	f.Add([]byte("{\"Action\":\"cont\",\"Package\":\"p\",\"Test\":\"/\",\"Elapsed\":-1e300}\nx\n{"))
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(t.TempDir(), "a")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		r, err := Build([]Input{{Job: "j", Path: path}}, "")
		if err != nil {
			t.Fatal(err)
		}
		written := filepath.Join(t.TempDir(), "totals.json")
		if err := os.WriteFile(written, r.JSON("c"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Draw(written); err != nil {
			t.Errorf("what is written cannot be drawn: %v", err)
		}
		r.Markdown()
		for _, line := range strings.Split(string(r.Folded()), "\n") {
			if strings.Contains(line, " -") {
				if i := strings.LastIndex(line, " "); strings.HasPrefix(line[i+1:], "-") {
					t.Errorf("a width below zero: %q", line)
				}
			}
		}
	})
}

// A test is told as failed once, whatever ran it, and only where nothing below it failed.
func TestTheFailed(t *testing.T) {
	first := stream("0 start p", "0 run p TestA", "0 run p TestA/x", "1 fail p TestA/x 1", "1 fail p TestA 1",
		"1 run p TestB", "1 run p TestB/x", "1 pass p TestB/x 0", "2 fail p TestB 1", "2 run p TestC", "3 pass p TestC 1",
		"3 fail p - 3",
		// A package that panicked or ran out of time has a test without an end.
		"0 start q", "0 run q TestH", "0 run q TestH/x", "5 fail q - 5",
		// A package that was cut off may have passed.
		"0 start r", "0 run r TestI",
		// A package fails with no test of it, as for TestMain.
		"0 start s", "0 run s TestOK", "1 pass s TestOK 1", "2 fail s - 2")
	// As go test says it of a package that does not build.
	failedBuild := `{"Time":"2026-05-01T10:00:09Z","Action":"start","Package":"b"}
{"Time":"2026-05-01T10:00:09Z","Action":"fail","Package":"b","Elapsed":0,"FailedBuild":"b [b.test]"}
`
	r := build(t, "", [2]string{"tests", first + failedBuild}, [2]string{"race", stream("10 start p", "10 run p TestA",
		"10 run p TestA/x", "11 fail p TestA/x 1", "11 fail p TestA 1", "11 fail p - 1")})
	var got []string
	for _, f := range r.Failed() {
		got = append(got, fmt.Sprintf("%s %s %s", f.Package, f.Test, f.At.Format("04:05")))
	}
	want := []string{"b  00:09", "p TestA/x 00:03", "p TestB 00:03", "q TestH/x 00:05", "s  00:02"}
	if !slices.Equal(got, want) {
		t.Errorf("failed %q, want %q", got, want)
	}
}
