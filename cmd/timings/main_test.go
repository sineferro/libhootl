// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/net/sentry/sentrytest"
)

const passed = `{"Time":"2026-05-01T10:00:00Z","Action":"start","Package":"p"}
{"Time":"2026-05-01T10:00:00Z","Action":"run","Package":"p","Test":"TestA"}
{"Time":"2026-05-01T10:00:01Z","Action":"pass","Package":"p","Test":"TestA","Elapsed":1}
{"Time":"2026-05-01T10:00:01Z","Action":"output","Package":"p","Output":"ok  \tp\t1.0s\n"}
{"Time":"2026-05-01T10:00:01Z","Action":"pass","Package":"p","Elapsed":1}
`

func TestTheCommandLine(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	files := map[string]string{"a.json": passed, "x=y.json": passed,
		"cpu.traces": "-----------+---\n      10ms   main.main\n-----------+---\n",
		"jobs": `{"jobs":[{"name":"unit / tests","workflow_name":"ci","started_at":"2026-05-01T10:00:00Z",` +
			`"completed_at":"2026-05-01T10:00:02Z","steps":[]}]}`}
	for name, text := range files {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		line   string
		code   exitcode.Code
		says   string
		stacks string
	}{
		{"report --out o1 a.json", exitcode.Done, "", "p;TestA 1000\n"},
		{"report --out o2 ./x=y.json", exitcode.Done, "", "p;TestA 1000\n"},
		{"report --out o3 --jobs jobs unit-tests=a.json", exitcode.Done, "", "ci;unit / tests;p;TestA 1000\n"},
		{"report --out o4 --jobs jobs a.json", exitcode.Done, "", "ci;a.json;p;TestA 1000\n"},
		{"report --out o5", exitcode.Done, "", ""},
		{"report a.json", exitcode.Usage, `"out" not set`, ""},
		{"report --out o6 none.json", exitcode.Usage, "none.json: no such file", ""},
		{"report --out o7 --jobs a=b a.json", exitcode.Usage, "no such file", ""},
		{"report --out= a.json", exitcode.Usage, "--out is given and empty", ""},
		{"profile --out p1 tests=cpu.traces", exitcode.Done, "", "tests;cpu;main.main 10\n"},
		{"profile --out p2 ./cpu.traces", exitcode.Done, "", "cpu.traces;cpu;main.main 10\n"},
		{"profile --out p3 --baseline cpu.traces tests=cpu.traces", exitcode.Done, "", "tests;cpu;main.main 10\n"},
		{"profile --out p4", exitcode.Done, "", ""},
		{"profile cpu.traces", exitcode.Usage, `"out" not set`, ""},
		{"profile --out p5 none.traces", exitcode.Usage, "none.traces: no such file", ""},
		{"profile --out p6 --baseline none cpu.traces", exitcode.Usage, "no such file", ""},
		{"profile --out p7 --baseline= cpu.traces", exitcode.Usage, "--baseline is given and empty", ""},
		{"report --out d1 --commit 0a1b2c3 a.json", exitcode.Done, "", "p;TestA 1000\n"},
		{"profile --out d2 --commit 0a1b2c3 tests=cpu.traces", exitcode.Done, "", "tests;cpu;main.main 10\n"},
		{"draw d1/totals.json", exitcode.Done, "<title>Test timings</title>", ""},
		{"draw d2/profile.json", exitcode.Done, "<title>CPU profile</title>", ""},
		{"draw a.json", exitcode.Usage, "a.json: not a file of timings", ""},
		{"draw none", exitcode.Usage, "no such file", ""},
		{"draw", exitcode.Usage, "accepts 1 arg", ""},
		{"record deep/er/t.json", exitcode.Done, "ok  \tp\t1.0s\n", ""},
		{"record", exitcode.Usage, "accepts 1 arg", ""},
		{"record .", exitcode.Usage, "is a directory", ""},
	} {
		var out bytes.Buffer
		root := root()
		root.SetIn(strings.NewReader(passed))
		got := program.Run(t.Context(), root, strings.Fields(c.line), &out, &out)
		if got != c.code || !strings.Contains(out.String(), c.says) {
			t.Errorf("timings %s: exit code %d, want %d with %q:\n%.300s", c.line, got, c.code, c.says, &out)
		}
		if out := strings.Fields(c.line); c.stacks != "" {
			if text, err := os.ReadFile(filepath.Join(out[2], "folded.txt")); string(text) != c.stacks {
				t.Errorf("timings %s: %q %v, want %q", c.line, text, err, c.stacks)
			}
		}
	}
	for _, path := range []string{"d1/totals.json", "d2/profile.json"} {
		if text, err := os.ReadFile(path); !strings.Contains(string(text), `"commit":"0a1b2c3"`) {
			t.Errorf("%s has not the commit: %q %v", path, text, err)
		}
	}
	if pages, err := filepath.Glob("*/*.html"); err != nil || len(pages) != 0 {
		t.Errorf("pages were written: %q %v", pages, err)
	}
	if text, err := os.ReadFile("deep/er/t.json"); string(text) != passed {
		t.Errorf("record kept %q %v", text, err)
	}
}

// failing is the events of n tests that failed, with output that no event may have.
func failing(n int) string {
	var b strings.Builder
	b.WriteString(`{"Time":"2026-05-01T10:00:00Z","Action":"start","Package":"p"}` + "\n")
	for i := range n {
		fmt.Fprintf(&b, `{"Time":"2026-05-01T10:00:00Z","Action":"run","Package":"p","Test":"Test%02d"}
{"Time":"2026-05-01T10:00:00Z","Action":"output","Package":"p","Test":"Test%02[1]d","Output":"canary\n"}
{"Time":"2026-05-01T10:00:01Z","Action":"fail","Package":"p","Test":"Test%02[1]d","Elapsed":1}
`, i)
	}
	end := "fail"
	if n == 0 {
		end = "pass"
	}
	fmt.Fprintf(&b, `{"Time":"2026-05-01T10:00:02Z","Action":"%s","Package":"p","Elapsed":2}`+"\n", end)
	return b.String()
}

func requests(s *sentrytest.Server) (all []string) {
	for {
		select {
		case r := <-s.Got:
			all = append(all, r.Raw)
		default:
			return all
		}
	}
}

func reportFailed(t *testing.T, events string, args ...string) (exitcode.Code, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "a.json")
	if err := os.WriteFile(path, []byte(events), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	line := append(append([]string{"report", "--out", filepath.Join(dir, "out")}, args...), path)
	code := program.Run(t.Context(), root(), line, &out, &out)
	if _, err := os.Stat(filepath.Join(dir, "out", "summary.md")); err != nil {
		t.Errorf("no summary: %v", err)
	}
	return code, out.String()
}

func TestFailedTestsGoToSentry(t *testing.T) {
	// The command sets the time of what it sends to UTC itself.
	local := time.Local
	time.Local = time.FixedZone("elsewhere", 7200)
	t.Cleanup(func() { time.Local = local })
	for _, c := range []struct{ failed, events int }{{0, 0}, {1, 1}, {20, 20}, {25, 21}} {
		s := sentrytest.Serve(t, "")
		t.Setenv("TIMINGS_SENTRY_DSN", s.DSN("7"))
		if code, out := reportFailed(t, failing(c.failed), "--program", "lamp", "--commit", "0a1b2c3"); code != exitcode.Done {
			t.Fatalf("%d failed: exit code %d: %s", c.failed, code, out)
		}
		got := requests(s)
		if len(got) != c.events {
			t.Fatalf("%d failed: %d events, want %d", c.failed, len(got), c.events)
		}
		for i, raw := range got {
			want := []string{`"release":"lamp@0a1b2c3"`, `"environment":"test"`, fmt.Sprintf(`"value":"Test%02d"`, i),
				`"timestamp":"2026-05-01T10:00:02Z"`}
			if i == 20 {
				want[2] = `"value":"5 more"`
				want = want[:3]
			}
			for _, w := range want {
				if !strings.Contains(raw, w) {
					t.Errorf("%d failed: event %d lacks %s:\n%s", c.failed, i, w, raw)
				}
			}
			if strings.Contains(raw, "canary") || !utcSent.MatchString(raw) {
				t.Errorf("%d failed: event %d has output, or a local time:\n%s", c.failed, i, raw)
			}
		}
	}
}

var utcSent = regexp.MustCompile(`"sent_at":"[0-9T:.-]+Z"`)

func TestNoSentryUnasked(t *testing.T) {
	s := sentrytest.Serve(t, "")
	t.Setenv("SENTRY_DSN", s.DSN("7"))
	t.Setenv("TIMINGS_SENTRY_DSN", "")
	if code, out := reportFailed(t, failing(1)); code != exitcode.Done || len(requests(s)) != 0 {
		t.Errorf("without a DSN: exit code %d, or a request: %s", code, out)
	}
	t.Setenv("TIMINGS_SENTRY_DSN", "canary://nowhere")
	code, out := reportFailed(t, failing(1))
	if code != exitcode.Usage || !strings.Contains(out, "TIMINGS_SENTRY_DSN is no DSN") || strings.Contains(out, "canary:") {
		t.Errorf("a wrong DSN: exit code %d: %s", code, out)
	}
}

// A Sentry that does not answer holds the command no longer than its time for all events.
func TestASilentSentry(t *testing.T) {
	driven := clock.NewDriven(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	old := clocked
	clocked = func() clock.Clock { return driven }
	t.Cleanup(func() { clocked = old })
	s := sentrytest.Silent(t)
	t.Setenv("TIMINGS_SENTRY_DSN", s.DSN("7"))
	done := make(chan exitcode.Code)
	events := failing(3)
	go func() {
		code, _ := reportFailed(t, events)
		done <- code
	}()
	<-s.Got
	driven.Advance(sendWithin)
	if code := <-done; code != exitcode.Done {
		t.Errorf("exit code %d", code)
	}
}
