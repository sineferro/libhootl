// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// field is a field of a message of protocol buffers: a number for a uint64, else bytes with their length.
func field(number int, value any) []byte {
	switch v := value.(type) {
	case uint64:
		return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(number)<<3), v)
	case string:
		return field(number, []byte(v))
	case []byte:
		b := binary.AppendUvarint(binary.AppendUvarint(nil, uint64(number)<<3|2), uint64(len(v)))
		return append(b, v...)
	}
	panic("no such field")
}

// cpuProfile is a CPU profile in the form of pprof, which go tool pprof reads also without gzip. Each sample is the
// milliseconds of one function that main.main called.
func cpuProfile(samples map[string]uint64) string {
	names := []string{"", "cpu", "nanoseconds", "main.main"}
	out := field(1, slices.Concat(field(1, uint64(1)), field(2, uint64(2))))
	function := func(id uint64) {
		out = append(out, field(4, slices.Concat(field(1, id), field(4, field(1, id))))...)
		out = append(out, field(5, slices.Concat(field(1, id), field(2, id+2)))...)
	}
	function(1)
	for name, ms := range samples {
		names = append(names, name)
		id := uint64(len(names) - 3)
		function(id)
		stack := binary.AppendUvarint(binary.AppendUvarint(nil, id), 1)
		out = append(out, field(2, slices.Concat(field(1, stack), field(2, binary.AppendUvarint(nil, ms*1e6))))...)
	}
	for _, name := range names {
		out = append(out, field(6, name)...)
	}
	return string(out)
}

func TestTheProfileAction(t *testing.T) {
	dir, write, player, use := playing(t)
	write("two/net__wire.pb.gz", cpuProfile(map[string]uint64{"p.read": 30}), 0o600)
	write("two/redfish.pb.gz", cpuProfile(map[string]uint64{"p.get": 10}), 0o600)
	write("bench/plant.pb.gz", cpuProfile(map[string]uint64{"p.step": 20}), 0o600)
	write("none/idle.pb.gz", cpuProfile(nil), 0o600)
	write("broken/a.pb.gz", "no profile", 0o600)
	write("broken/b.pb.gz", cpuProfile(map[string]uint64{"p.get": 10}), 0o600)
	before := write("before", cpuProfile(map[string]uint64{"p.read": 10, "p.get": 30}), 0o600)
	const grew = "## Grew most in tests since the baseline"
	for name, c := range map[string]struct {
		tests, benchmarks, baseline, last string
		warns                             string
		stacks                            []string
		summary                           []string
		files                             []string
	}{
		"two packages": {tests: "two", benchmarks: "gone",
			stacks:  []string{"tests;net/wire;main.main;p.read 30", "tests;redfish;main.main;p.get 10"},
			summary: []string{"| 75.0% | 30 ms | `p.read` |", "No baseline to compare with."},
			files:   []string{"profile.json", "profile-tests.pb.gz", "top.txt"}},
		"benchmarks and a baseline": {tests: "two", benchmarks: "bench", baseline: before,
			stacks: []string{"benchmarks;plant;main.main;p.step 20", "tests;net/wire;main.main;p.read 30",
				"tests;redfish;main.main;p.get 10"},
			summary: []string{"## benchmarks", grew, "| 50.0 | 75.0% | 25.0% | `p.read` |"},
			files:   []string{"profile-benchmarks.pb.gz", "profile-tests.pb.gz"}},
		"the baseline of the last run of main": {tests: "two", last: before, summary: []string{grew}},
		"no samples":                           {tests: "none", last: before, summary: []string{"No samples."}},
		"no profiles": {tests: "gone", last: before, warns: "::warning::profile: no profiles in",
			summary: []string{"# CPU profile"}},
		"a broken profile": {tests: "broken", warns: "::warning::profile: cannot read a.pb.gz",
			stacks: []string{"tests;b;main.main;p.get 10"}, files: []string{"profile-tests.pb.gz"}},
	} {
		run := t.TempDir()
		summary := filepath.Join(run, "summary")
		inputs := []string{"tests=" + filepath.Join(dir, c.tests), "benchmarks="}
		if c.benchmarks != "" {
			inputs[1] += filepath.Join(dir, c.benchmarks)
		}
		if c.baseline != "" {
			inputs = append(inputs, "baseline="+c.baseline)
		}
		cmd := exec.Command(player, append(append(append([]string{"start"}, use...),
			filepath.Join(run, "record"), "../../actions/profile"), inputs...)...)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "BEFORE="+c.last,
			"GITHUB_SHA=0a1b2c3",
			"GITHUB_WORKFLOW_REF=o/r/.github/workflows/profile.yml@refs/heads/main",
			"UPLOADED="+run, "RUNNER_TEMP="+run, "GITHUB_WORKSPACE="+run, "GITHUB_STEP_SUMMARY="+summary, "GITHUB_REPOSITORY=o/r")
		out, err := cmd.CombinedOutput()
		warned := strings.Contains(string(out), "::warning::")
		if err != nil || !strings.Contains(string(out), c.warns) || c.warns == "" && warned {
			t.Errorf("%s: %v, want %q:\n%s", name, err, c.warns, out)
		}
		uploaded := filepath.Join(run, "profile")
		for _, f := range c.files {
			if info, err := os.Stat(filepath.Join(uploaded, f)); err != nil || info.Size() == 0 {
				t.Errorf("%s: %s is not uploaded: %v", name, f, err)
			}
		}
		if c.stacks != nil {
			text, err := os.ReadFile(filepath.Join(uploaded, "folded.txt"))
			if got := strings.Split(strings.TrimSpace(string(text)), "\n"); !slices.Equal(got, c.stacks) {
				t.Errorf("%s: folded %q %v, want %q", name, got, err, c.stacks)
			}
		}
		if pages, err := filepath.Glob(filepath.Join(uploaded, "*.html")); err != nil || len(pages) != 0 {
			t.Errorf("%s: pages were uploaded: %q %v", name, pages, err)
		}
		file, err := os.ReadFile(filepath.Join(uploaded, "profile.json"))
		if !strings.Contains(string(file), `"commit":"0a1b2c3"`) {
			t.Errorf("%s: the file is %q %v", name, file, err)
		}
		text, err := os.ReadFile(summary)
		for _, w := range c.summary {
			if !strings.Contains(string(text), w) {
				t.Errorf("%s: the summary lacks %q: %v\n%s", name, w, err, text)
			}
		}
	}
}
