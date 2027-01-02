// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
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
	if text, err := os.ReadFile("deep/er/t.json"); string(text) != passed {
		t.Errorf("record kept %q %v", text, err)
	}
}
