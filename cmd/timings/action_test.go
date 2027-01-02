// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// gh answers as the gh of GitHub does for the calls that the action makes. FAIL names one that fails.
const gh = `#!/usr/bin/env bash
set -eu
case "$*" in
*/jobs*) [[ ${FAIL:-} != jobs ]] || exit 1
	echo '{"jobs":[{"name":"unit / tests","workflow_name":"ci","started_at":"2026-05-01T10:00:00Z",'
	echo '"completed_at":"2026-05-01T10:00:02Z","steps":[]}]}' ;;
*/artifacts*) [[ ${FAIL:-} != artifacts ]] || exit 1
	printf '%s\n' timings-unit-tests coverage 'timings-no job' ;;
'run download '*) [[ ${FAIL:-} != download ]] || exit 1
	while [[ $1 != -n ]]; do shift; done
	mkdir -p "$4"
	[[ $2 != timings-unit-tests ]] || cp "$EVENTS" "$4/test.json" ;;
*) exit 2 ;;
esac
`

// The stand-ins for the actions of others: the upload keeps a copy of what it is given.
var standIns = map[string]string{
	"setup-go": `inputs: {go-version-file: {}, cache: {}}
runs: {using: composite, steps: [{shell: bash, run: "test -f '${{ inputs.go-version-file }}'"}]}`,
	"upload-artifact": `inputs: {name: {}, path: {}, overwrite: {}}
runs: {using: composite, steps: [{shell: bash, run: "cp -r '${{ inputs.path }}' \"$UPLOADED/${{ inputs.name }}\""}]}`,
}

func TestTheAction(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the action is for runners with Linux")
	}
	dir := t.TempDir()
	write := func(name, text string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("bin/gh", gh, 0o700)
	events := write("events", passed, 0o600)
	var use []string
	for name, text := range standIns {
		write(name+"/action.yml", text, 0o600)
		use = append(use, "-use", "actions/"+name+"="+filepath.Join(dir, name))
	}
	player := filepath.Join(dir, "playaction")
	if out, err := exec.Command("go", "build", "-o", player, "../../internal/playaction").CombinedOutput(); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	for _, c := range []struct {
		fail, says, stacks string
	}{
		{"", "", "ci;unit / tests;p;TestA 1000\n"},
		{"jobs", "::warning::timings: cannot read the jobs", "p;TestA 1000\n"},
		{"artifacts", "::warning::timings: cannot list the artifacts", ""},
		{"download", "::warning::timings: cannot fetch timings-unit-tests", ""},
	} {
		run := t.TempDir()
		summary := filepath.Join(run, "summary")
		cmd := exec.Command(player, append(append([]string{"start"}, use...),
			filepath.Join(run, "record"), "../../actions/timings")...)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "FAIL="+c.fail,
			"EVENTS="+events, "UPLOADED="+run, "RUNNER_TEMP="+run, "GITHUB_WORKSPACE="+run, "GITHUB_STEP_SUMMARY="+summary,
			"GITHUB_REPOSITORY=o/r", "GITHUB_RUN_ID=7")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), c.says) || c.says == "" && strings.Contains(string(out), "::warning::") {
			t.Errorf("%q failing: %v, want %q:\n%s", c.fail, err, c.says, out)
		}
		stacks, err := os.ReadFile(filepath.Join(run, "timings", "folded.txt"))
		if err != nil || string(stacks) != c.stacks {
			t.Errorf("%q failing: uploaded %q %v, want %q", c.fail, stacks, err, c.stacks)
		}
		if text, err := os.ReadFile(summary); err != nil || !strings.Contains(string(text), "# Test timings") {
			t.Errorf("%q failing: the summary is %q %v", c.fail, text, err)
		}
	}
}
