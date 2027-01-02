// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/net/sentry/sentrytest"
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
'run download 41 -R o/r -n profile '*) while [[ $1 != -D ]]; do shift; done
	mkdir -p "$2"
	cp "$BEFORE" "$2/profile-tests.pb.gz" ;;
'run download '*) [[ ${FAIL:-} != download ]] || exit 1
	while [[ $1 != -n ]]; do shift; done
	mkdir -p "$4"
	[[ $2 != timings-unit-tests ]] || cp "$EVENTS" "$4/test.json" ;;
'run list -R o/r --workflow profile.yml --branch main --event push --status success '*) [[ -n ${BEFORE:-} ]] || exit 0
	echo 41 ;;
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

// playing makes a directory with the stand-ins for gh and the actions of others, and the player of actions.
func playing(t *testing.T) (dir string, write func(string, string, os.FileMode) string, player string, use []string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the action is for runners with Linux")
	}
	dir = t.TempDir()
	write = func(name, text string, mode os.FileMode) string {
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
	for name, text := range standIns {
		write(name+"/action.yml", text, 0o600)
		use = append(use, "-use", "actions/"+name+"="+filepath.Join(dir, name))
	}
	player = filepath.Join(dir, "playaction")
	if out, err := exec.Command("go", "build", "-o", player, "../../internal/playaction").CombinedOutput(); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	return dir, write, player, use
}

func TestTheAction(t *testing.T) {
	dir, write, player, use := playing(t)
	events := write("events", passed, 0o600)
	// The DSN is the input alone: what the job has for itself is not it.
	sentry := sentrytest.Serve(t, "")
	write("failing/test.json", failing(1), 0o600)
	for _, c := range []struct {
		inputs []string
		events int
		says   string
	}{
		{nil, 0, ""},
		{[]string{"sentry-dsn=" + sentry.DSN("7")}, 1, ""},
		{[]string{"sentry-dsn=wrong"}, 0, "::warning::timings: the command failed"},
	} {
		run := t.TempDir()
		summary := filepath.Join(run, "summary")
		cmd := exec.Command(player, append(append(append([]string{"start"}, use...),
			filepath.Join(run, "record"), "../../actions/timings"), c.inputs...)...)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "SENTRY_DSN="+sentry.DSN("8"),
			"TIMINGS_SENTRY_DSN="+sentry.DSN("9"), "EVENTS="+filepath.Join(dir, "failing", "test.json"), "UPLOADED="+run,
			"RUNNER_TEMP="+run, "GITHUB_WORKSPACE="+run, "GITHUB_STEP_SUMMARY="+summary, "GITHUB_REPOSITORY=o/lamp",
			"GITHUB_SHA=0a1b2c3", "GITHUB_RUN_ID=7")
		out, err := cmd.CombinedOutput()
		got := requests(sentry)
		if err != nil || len(got) != c.events || !strings.Contains(string(out), c.says) {
			t.Errorf("%q: %v, %d events, want %d:\n%s", c.inputs, err, len(got), c.events, out)
		}
		if len(got) == 1 && (!strings.Contains(got[0], `"release":"lamp@0a1b2c3"`) || !strings.Contains(got[0], "POST /api/7/")) {
			t.Errorf("%q: the request is\n%s", c.inputs, got[0])
		}
		if text, err := os.ReadFile(summary); err != nil || !strings.Contains(string(text), "# Test timings") {
			t.Errorf("%q: the summary is %q %v", c.inputs, text, err)
		}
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
			"GITHUB_REPOSITORY=o/r", "GITHUB_SHA=0a1b2c3", "GITHUB_RUN_ID=7")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), c.says) || c.says == "" && strings.Contains(string(out), "::warning::") {
			t.Errorf("%q failing: %v, want %q:\n%s", c.fail, err, c.says, out)
		}
		stacks, err := os.ReadFile(filepath.Join(run, "timings", "folded.txt"))
		if err != nil || string(stacks) != c.stacks {
			t.Errorf("%q failing: uploaded %q %v, want %q", c.fail, stacks, err, c.stacks)
		}
		file, err := os.ReadFile(filepath.Join(run, "timings", "totals.json"))
		if !strings.Contains(string(file), `"commit":"0a1b2c3"`) {
			t.Errorf("%q failing: the file is %q %v", c.fail, file, err)
		}
		if pages, err := filepath.Glob(filepath.Join(run, "timings", "*.html")); err != nil || len(pages) != 0 {
			t.Errorf("%q failing: pages were uploaded: %q %v", c.fail, pages, err)
		}
		if text, err := os.ReadFile(summary); err != nil || !strings.Contains(string(text), "# Test timings") {
			t.Errorf("%q failing: the summary is %q %v", c.fail, text, err)
		}
	}
}
