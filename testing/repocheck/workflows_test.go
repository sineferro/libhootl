// SPDX-License-Identifier: BSD-3-Clause

package repocheck_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/testing/repocheck"
)

const checked = `# Says: nothing: at all
SHELL := bash
TIMES  = $(shell date: +%s)
.PHONY: check lint
## check: lint: and more
check: COUNT := 1
check: lint \
	both # and no-such
	@echo 'left out: image, unseen-too, not-unseen'
check: vet
both: test race | dir
lint test race vet:
	@echo unseen
image: ; docker build .
unseen:
dir: both
`

func workflow(steps string) map[string]string {
	return map[string]string{"Makefile": checked, ".github/workflows/a.yml": "on: push\njobs:\n  one:\n    steps:\n" + steps}
}

func TestWorkflows(t *testing.T) {
	const at = ".github/workflows/a.yml:5: "
	for _, c := range []struct{ run, want string }{
		{"make lint", ""},
		{"make lint test  race vet", ""},
		{"make both COUNT=1", ""},
		{"make check", ""},
		{`make race FLAGS="-count=1 -p=2" DIR="$RUNNER_TEMP/a" X='a b' Y=`, ""},
		{"make lint OS=${{ matrix.os && 'a b' }} PART=1/2", ""},
		{"make image", "make check does not run image"},
		{"make lint image OS=a", "make check does not run image"},
		{"make unseen", "make check does not run unseen"},
		{"make dir", ""},
		{"make no-such", "make check does not run no-such"},
		{"make", `"make" is not one make of targets`},
		{"make COUNT=1", `"make COUNT=1" is not one make of targets`},
		{"make -k lint", `"make -k lint" is not one make of targets`},
		{"make -C theirs lint", `"make -C theirs lint" is not one make of targets`},
		{"make -C /theirs lint", `"make -C /theirs lint" is not one make of targets`},
		{"make lint && go test", `"make lint && go test" is not one make of targets`},
		{"make lint; true", `"make lint; true" is not one make of targets`},
		{"make lint COUNT=$(cat a)", `"make lint COUNT=$(cat a)" is not one make of targets`},
		{`make lint COUNT="$(cat a)"`, `"make lint COUNT=\"$(cat a)\"" is not one make of targets`},
		{"make lint || true", `"make lint || true" is not one make of targets`},
		{"make lint > a", `"make lint > a" is not one make of targets`},
		{"go test ./...", `"go test ./..." is not one make of targets`},
		{"maker lint", `"maker lint" is not one make of targets`},
	} {
		t.Run(c.run, func(t *testing.T) {
			r := repocheck.Open(t, tree(t, workflow("      - run: "+c.run+"\n")))
			var want []string
			if c.want != "" {
				want = []string{at + c.want}
			}
			wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, repocheck.Workflows{}) }), want...)
		})
	}
}

func TestWorkflowsSteps(t *testing.T) {
	steps := `      - uses: somebody/checkout@v1
      - name: more than one
        run: |
          make lint
          make test
      - run: make image
      - run: sudo install it
`
	t.Run("each step that check does not cover is told of", func(t *testing.T) {
		r := repocheck.Open(t, tree(t, workflow(steps)))
		wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, repocheck.Workflows{}) }),
			`.github/workflows/a.yml:10: make check does not run image`,
			`.github/workflows/a.yml:11: "sudo install it" is not one make of targets`,
			`.github/workflows/a.yml:7: "make lint\nmake test" is not one make of targets`)
	})
	t.Run("an exception is by the target, the name of the step or its command", func(t *testing.T) {
		r := repocheck.Open(t, tree(t, workflow(steps+"      - name: set up\n        run: sudo mount it\n")))
		w := repocheck.Workflows{Except: map[string]string{"make image": "a", "make lint\nmake test": "b", "sudo install it": "c",
			"set up": "d"}}
		wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, w) }))
	})
	t.Run("the name of a step that runs make or go is no exception", func(t *testing.T) {
		w := repocheck.Workflows{Except: map[string]string{"named": "a"}}
		for run, refused := range map[string]bool{
			"make lint && ls": true, "cd a; make": true, "(go vet)": true, "x=$(go env GOOS)": true, "sudo /usr/bin/make a": true,
			"A=1 go test\ntrue": true, "cat go.mod": false, "maker a": false, "scripts/make.sh": false, "a-go b": false,
			"PATH=/usr/local/go/bin:$PATH a": false,
		} {
			step, err := json.Marshal(run)
			if err != nil {
				t.Fatal(err)
			}
			r := repocheck.Open(t, tree(t, workflow("      - name: named\n        run: "+string(step)+"\n")))
			var want []string
			if refused {
				want = []string{`"named" is an exception, and nothing needs it`,
					fmt.Sprintf(".github/workflows/a.yml:6: %q is not one make of targets", run)}
			}
			wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, w) }), want...)
		}
	})
	t.Run("an exception needs a use, a reason, and a word of check about it", func(t *testing.T) {
		r := repocheck.Open(t, tree(t, workflow("      - run: make image\n      - run: make unseen\n      - run: go vet\n")))
		w := repocheck.Workflows{Except: map[string]string{"make image": "a", "make unseen": "b", "go vet": "", "make lint": "c",
			"gone": "d"}}
		wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, w) }),
			`"go vet" is an exception without a reason`,
			`"gone" is an exception, and nothing needs it`,
			`"make lint" is an exception, and nothing needs it`,
			`.github/workflows/a.yml:7: "go vet" is not one make of targets`,
			"make check does not say that it leaves out unseen")
	})
	t.Run("the make of another project is a command like any other", func(t *testing.T) {
		r := repocheck.Open(t, tree(t, workflow("      - run: make -C theirs all\n")))
		w := repocheck.Workflows{Except: map[string]string{"make -C theirs all": "a"}}
		wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, w) }))
	})
	t.Run("an exception for a target does not cover the make of another project", func(t *testing.T) {
		r := repocheck.Open(t, tree(t, workflow(
			"      - run: make image\n      - run: make image\n        working-directory: theirs\n")))
		w := repocheck.Workflows{Except: map[string]string{"make image": "a"}}
		wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, w) }),
			`"make image" is an exception for a target of this repository and for a step elsewhere`)
	})
}

// Only a make in the directory of the repository is one of its targets.
func TestWorkflowsDirectory(t *testing.T) {
	const theirs = `.github/workflows/a.yml:5: "make lint" in theirs is not one make of targets`
	for _, c := range []struct{ name, dir, run, step, job, workflow, want string }{
		{"a step", "", "make lint", "theirs", "", "", theirs},
		{"a job", "", "make lint", "", "theirs", "", theirs},
		{"a workflow", "", "make lint", "", "", "theirs", theirs},
		{"the step before the job", "", "make lint", ".", "theirs", "theirs", ""},
		{"the job before the workflow", "", "make lint", "", "./", "theirs", ""},
		{"with -C from there", "", "make -C .. lint", "theirs", "", "",
			`.github/workflows/a.yml:5: "make -C .. lint" in theirs is not one make of targets`},
		{"a value not known here", "", "make lint", "${{ matrix.dir }}", "", "",
			`.github/workflows/a.yml:5: "make lint" in ${{ matrix.dir }} is not one make of targets`},
		{"checked out in a directory, by -C", "ours", "make -C ours lint", "", "", "", ""},
		{"checked out in a directory, by the step's", "ours", "make lint", "ours", "", "", ""},
		{"checked out in a directory, by both", "ours/a", "make -C a lint", "", "ours", "", ""},
		{"checked out in a directory, and not there", "ours", "make lint", "", "", "",
			`.github/workflows/a.yml:5: "make lint" is not one make of targets`},
		{"checked out in a directory, and further down", "ours", "make -C ours lint", "ours", "", "",
			`.github/workflows/a.yml:5: "make -C ours lint" in ours is not one make of targets`},
	} {
		t.Run(c.name, func(t *testing.T) {
			steps := "      - run: " + c.run + "\n"
			if c.step != "" {
				steps += "        working-directory: " + c.step + "\n"
			}
			if c.job != "" {
				steps += "    defaults:\n      run:\n        working-directory: " + c.job + "\n"
			}
			if c.workflow != "" {
				steps += "defaults:\n  run:\n    working-directory: " + c.workflow + "\n"
			}
			var want []string
			if c.want != "" {
				want = []string{c.want}
			}
			r := repocheck.Open(t, tree(t, workflow(steps)))
			wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, repocheck.Workflows{Dir: c.dir}) }), want...)
		})
	}
}

// A workflow is looked at unless it is left out for a reason.
func TestWorkflowsSkip(t *testing.T) {
	files := workflow("      - run: make lint\n")
	files[".github/workflows/b.yml"] = "jobs: {one: {steps: [{run: b}]}}\n"
	files[".github/workflows/c.yaml"] = "jobs: {one: {steps: [{run: c}]}}\n"
	files[".github/workflows/README.md"] = "no: workflow: at all\n"
	files[".github/other.yml"] = "no: workflow: at all\n"
	r := repocheck.Open(t, tree(t, files))
	const b = `.github/workflows/b.yml:1: "b" is not one make of targets`
	const c = `.github/workflows/c.yaml:1: "c" is not one make of targets`
	for name, c := range map[string]struct {
		skip map[string]string
		want []string
	}{
		"none":             {nil, []string{b, c}},
		"one":              {map[string]string{"b.yml": "why"}, []string{c}},
		"without a reason": {map[string]string{"b.yml": "", "c.yaml": "why"}, []string{"b.yml is left out without a reason"}},
		"not there": {map[string]string{"b.yml": "why", "c.yaml": "why", "d.yml": "why"},
			[]string{"d.yml is left out, and is not there"}},
		"all": {map[string]string{"a.yml": "why", "b.yml": "why", "c.yaml": "why"}, []string{"there is no workflow to look at"}},
	} {
		t.Run(name, func(t *testing.T) {
			wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, repocheck.Workflows{Skip: c.skip}) }), c.want...)
		})
	}
}

// The job that branch protection requires sees how all others ended.
func TestWorkflowsRollUp(t *testing.T) {
	const at, results = ".github/workflows/a.yml:8: the job all ", "R: \"${{ join(needs.*.result, ' ') }}\""
	for name, c := range map[string]struct {
		needs, condition, env, run, more string
		want                             []string
	}{
		"as it should be":      {"[one, two]", "${{ !cancelled() }}", results, "make judge", "", nil},
		"by the whole context": {"[one, two]", "always()", "R: \"${{ toJSON(needs) }}\"", "make judge", "", nil},
		"a job left out": {"one", "${{ !cancelled() }}", results, "make judge", "",
			[]string{at + "does not need the job two"}},
		"no condition": {"[one, two]", "", results, "make judge", "",
			[]string{at + "does not run after a job failed: it needs if: ${{ !cancelled() }}"}},
		"a condition that can skip it": {"[one, two]", "${{ !cancelled() && github.ref == 'a' }}", results, "make judge", "",
			[]string{at + "does not run after a job failed: it needs if: ${{ !cancelled() }}"}},
		"results listed by hand": {"[one, two]", "${{ !cancelled() }}", "R: \"${{ needs.one.result }}\"", "make judge", "",
			[]string{at + "gives its target neither needs.*.result nor toJSON(needs)"}},
		"none": {"[one, two]", "", results, "make lint", "", []string{"no job runs make judge"}},
		"a step more that check does not run": {"[one, two]", "${{ !cancelled() }}", results, "make judge",
			"      - run: make image\n",
			[]string{".github/workflows/a.yml:9: make check does not run image"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := repocheck.Open(t, tree(t, map[string]string{"Makefile": checked + "judge:\n",
				".github/workflows/a.yml": "jobs:\n" +
					"  one: {steps: [{run: make lint}, {if: \"${{ !cancelled() }}\", run: make test}]}\n" +
					"  two: {env: \"${{ matrix.env }}\", steps: [{run: make race}]}\n" +
					"  all:\n    needs: " + c.needs + "\n    if: " + c.condition + "\n    steps:\n" +
					"      - {env: {" + c.env + "}, run: " + c.run + "}\n" + c.more}))
			wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, repocheck.Workflows{RollUp: "judge"}) }), c.want...)
		})
	}
}

// A required job that a pull request does not start keeps it waiting for ever.
func TestWorkflowsRollUpOfEveryPullRequest(t *testing.T) {
	for on, refused := range map[string]bool{
		"pull_request": false, "[push, pull_request]": false, "{pull_request: }": false,
		"{push: {paths: [a]}, pull_request: {branches: [main]}}": false,
		"{pull_request: {paths-ignore: [docs/**]}}":              true, "{pull_request: {paths: [a]}}": true,
	} {
		t.Run(on, func(t *testing.T) {
			r := repocheck.Open(t, tree(t, map[string]string{"Makefile": checked,
				".github/workflows/a.yml": "on: " + on + "\njobs:\n" +
					"  all: {if: always(), steps: [{env: {R: \"${{ toJSON(needs) }}\"}, run: make judge}]}\n"}))
			var want []string
			if refused {
				want = []string{
					".github/workflows/a.yml:1: the job all never runs for a pull request that paths or paths-ignore leaves out"}
			}
			wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, repocheck.Workflows{RollUp: "judge"}) }), want...)
		})
	}
}

func TestWorkflowsNeedSomethingToCheck(t *testing.T) {
	const step = "      - run: make lint\n"
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"no Makefile", map[string]string{"a": ""}, "there is no Makefile at the root"},
		{"no target check", map[string]string{"Makefile": "checks:\n"}, "the Makefile has no target check"},
		{"no workflow", map[string]string{"Makefile": checked}, "there is no workflow to look at"},
		{"no step", workflow("      - uses: a/b@v1\n"), ".github/workflows/a.yml: no step runs a command"},
		{"a prerequisite in a variable", map[string]string{"Makefile": "check: $(ALL) lint\n",
			".github/workflows/a.yml": workflow(step)[".github/workflows/a.yml"]},
			"the Makefile gives check the prerequisite $(ALL), whose value is not known here"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := repocheck.Open(t, tree(t, c.files))
			wants(t, wrongs(t, func(t testing.TB) { r.Workflows(t, repocheck.Workflows{}) }), c.want)
		})
	}
	t.Run("a workflow that is broken", func(t *testing.T) {
		files := workflow(step)
		files[".github/workflows/b.yml"] = "a: b: c\n"
		r := repocheck.Open(t, tree(t, files))
		got := wrongs(t, func(t testing.TB) { r.Workflows(t, repocheck.Workflows{}) })
		if len(got) != 1 || !strings.Contains(got[0], ".github/workflows/b.yml") {
			t.Errorf("told %q", got)
		}
	})
}

// Whatever a step and a Makefile hold, no step passes that is more than one make.
func FuzzWorkflows(f *testing.F) {
	for _, run := range []string{"make lint", "make lint COUNT=1 X=\"$HOME/a\" Y='; b'", "make lint OS=${{ matrix.os }}",
		"make lint; true", "make lint X=\"$(a)\"", "make lint\nmake test", "make lint X=${{ a }}|b", "go test"} {
		f.Add(run, checked)
	}
	f.Add("make a", "check: a\\\n b $(c)\na b:: ; d\n\tcheck\n: a\n")
	quoted := regexp.MustCompile(`\$\{\{.*?\}\}|'[^']*'|"[^"` + "`" + `()]*"`)
	f.Fuzz(func(t *testing.T, run, makefile string) {
		step, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		files := workflow("      - run: " + string(step) + "\n")
		files["Makefile"] = makefile
		r := repocheck.Open(t, tree(t, files))
		said := wrongs(t, func(t testing.TB) { r.Workflows(t, repocheck.Workflows{}) })
		run = strings.TrimSpace(run)
		one := strings.HasPrefix(run, "make ") && !strings.ContainsAny(quoted.ReplaceAllString(run, ""), "\n;|&<>()`$")
		if len(said) == 0 && !one {
			t.Errorf("%q passes", run)
		}
	})
}
