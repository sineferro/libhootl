// SPDX-License-Identifier: BSD-3-Clause

package repocheck

import (
	"cmp"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// Workflows says what the target check of the Makefile need not cover of the workflows of GitHub.
type Workflows struct {
	// Skip has the reason for each workflow that is not looked at, by its name in .github/workflows.
	Skip map[string]string
	// Dir is the directory that the workflows check the repository out in. It is empty if that is the workspace itself.
	Dir string
	// Except has the reason for each step that check does not cover. The name of a make target is "make NAME", and check has to
	// print that name. Any other step has its name in the workflow. If it has none, or its command has the word make or go, it
	// has its whole command here, so that the exception does not cover what the step runs later.
	Except map[string]string
	// RollUp is the target by which the last job of a workflow judges how the others ended, such as verdict, so that branch
	// protection has to require that job alone. It is no part of check. If it is set, a job of the workflows has to run it. That
	// job must need every other job of its workflow, run also after one failed, and give the target needs.*.result or
	// toJSON(needs), as a job that it did not see would fail unnoticed. Its workflow may not choose pull requests by their paths:
	// one that it leaves out would wait for that job for ever.
	RollUp string
}

var (
	expression = regexp.MustCompile(`\$\{\{.*?\}\}`)
	setting    = regexp.MustCompile(`^\w+=`)
	directory  = regexp.MustCompile(`^-C (\w[\w./-]*) +`)
	builds     = regexp.MustCompile(`(?:^|[^\w.-])(?:make|go)(?:[\s;&|)]|$)`)
	word       = regexp.MustCompile(`^(?:\w+=(?:"[^"` + "`" + `()]*"|'[^']*'|[\w./:,@+-]*)|\w[\w./-]*)(?: +|$)`)
	folded     = regexp.MustCompile(`[ \t]*\\\n[ \t]*`)
	// The whole condition, as anything beside it could skip the job, which GitHub counts as passed.
	runsAfterFailure = regexp.MustCompile(`^(?:\$\{\{ *)?(?:!cancelled|always)\(\)(?: *\}\})?$`)
	results          = regexp.MustCompile(`\$\{\{.*\b(?:needs\.\*\.result|toJSON\(needs\)).*\}\}`)

	rule = regexp.MustCompile(`^([^\s#:=][^#:=]*):(?:([^=:#;][^=#;]*))?(?:[#;].*)?$`)
)

// Workflows checks that make check runs what the workflows run, so that the two do not drift apart. Every step that runs a
// command must be one make of targets that check reaches by its prerequisites, with or without settings such as COUNT=1, or be
// an exception. It does not compare the settings, does not see what a recipe makes by itself, and takes what is within ifeq,
// ifdef or define in the Makefile as always there. Steps that use an action and jobs that call a workflow are not looked at.
func (r *Repo) Workflows(t testing.TB, w Workflows) {
	t.Helper()
	if !slices.Contains(r.files, "Makefile") {
		t.Fatal("there is no Makefile at the root")
	}
	made := parseMakefile(string(r.read(t, "Makefile")))
	if _, there := made.needs["check"]; !there {
		t.Fatal("the Makefile has no target check")
	}
	reached := map[string]bool{}
	made.reach(t, "check", reached)
	asTarget, asStep, looked, judged := map[string]bool{}, map[string]bool{}, false, false
	for _, file := range r.ours() {
		in, name := path.Split(file)
		if ext := path.Ext(name); in != ".github/workflows/" || ext != ".yml" && ext != ".yaml" {
			continue
		}
		if _, skip := w.Skip[name]; skip {
			continue
		}
		looked = true
		var says struct {
			On       yaml.Node
			Defaults defaults
			Jobs     map[string]job
		}
		if err := yaml.Unmarshal(r.read(t, file), &says); err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		steps := 0
		for id, job := range says.Jobs {
			for _, step := range job.Steps {
				if step.Run.IsZero() {
					continue
				}
				steps++
				run := strings.TrimSpace(step.Run.Value)
				dir := cmp.Or(step.Dir, job.Defaults.Run.Dir, says.Defaults.Run.Dir)
				targets := w.targets(dir, run)
				if targets == nil {
					called, where := step.Name, ""
					if called == "" || builds.MatchString(run) {
						called = run
					}
					if dir != "" {
						where = " in " + dir
					}
					if asStep[called] = true; w.Except[called] == "" {
						t.Errorf("%s:%d: %q%s is not one make of targets", file, step.Run.Line, called, where)
					}
				}
				for _, target := range targets {
					if target == w.RollUp {
						judged = true
						for _, wrong := range job.rollsUp(id, says.Jobs, step.Env) {
							t.Errorf("%s:%d: the job %s %s", file, step.Run.Line, id, wrong)
						}
						if choosesPaths(says.On) {
							t.Errorf("%s:%d: the job %s never runs for a pull request that paths or paths-ignore leaves out",
								file, says.On.Line, id)
						}
						continue
					}
					if reached[target] {
						continue
					}
					if asTarget["make "+target] = true; w.Except["make "+target] == "" {
						t.Errorf("%s:%d: make check does not run %s", file, step.Run.Line, target)
					}
				}
			}
		}
		if steps == 0 {
			t.Errorf("%s: no step runs a command", file)
		}
	}
	if !looked {
		t.Error("there is no workflow to look at")
	}
	if w.RollUp != "" && !judged {
		t.Errorf("no job runs make %s", w.RollUp)
	}
	for name, why := range w.Skip {
		if why == "" {
			t.Errorf("%s is left out without a reason", name)
		}
		if !slices.Contains(r.files, ".github/workflows/"+name) {
			t.Errorf("%s is left out, and is not there", name)
		}
	}
	for one, why := range w.Except {
		target := strings.TrimPrefix(one, "make ")
		switch {
		case why == "":
			t.Errorf("%q is an exception without a reason", one)
		case !asTarget[one] && !asStep[one]:
			t.Errorf("%q is an exception, and nothing needs it", one)
		case asTarget[one] && asStep[one]:
			t.Errorf("%q is an exception for a target of this repository and for a step elsewhere", one)
		case asTarget[one] &&
			!regexp.MustCompile(`(?:^|[^\w./-])`+regexp.QuoteMeta(target)+`(?:[^\w-]|$)`).MatchString(made.recipe):
			t.Errorf("make check does not say that it leaves out %s", target)
		}
	}
}

// defaults are what a workflow or a job sets for its steps.
type defaults struct {
	Run struct {
		Dir string `yaml:"working-directory"`
	}
}

type job struct {
	Defaults defaults
	If       string
	Needs    oneOrMore
	Env      env
	Steps    []struct {
		Name string
		Run  yaml.Node
		Env  env
		Dir  string `yaml:"working-directory"`
	}
}

type env map[string]string

// UnmarshalYAML takes a value that is one expression as if it had no variables that are known.
func (e *env) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return nil
	}
	return n.Decode((*map[string]string)(e))
}

type oneOrMore []string

func (o *oneOrMore) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*o = oneOrMore{n.Value}
		return nil
	}
	return n.Decode((*[]string)(o))
}

// rollsUp says what is wrong with a job that judges all others, in a step with the variables given.
func (j job) rollsUp(id string, all map[string]job, of env) (wrong []string) {
	for _, other := range slices.Sorted(maps.Keys(all)) {
		if other != id && !slices.Contains(j.Needs, other) {
			wrong = append(wrong, "does not need the job "+other)
		}
	}
	if !runsAfterFailure.MatchString(j.If) {
		wrong = append(wrong, "does not run after a job failed: it needs if: ${{ !cancelled() }}")
	}
	for _, vars := range []env{j.Env, of} {
		for _, value := range vars {
			if results.MatchString(value) {
				return wrong
			}
		}
	}
	return append(wrong, "gives its target neither needs.*.result nor toJSON(needs)")
}

func choosesPaths(on yaml.Node) bool {
	var events struct {
		PullRequest struct {
			Paths  []string
			Ignore []string `yaml:"paths-ignore"`
		} `yaml:"pull_request"`
	}
	// An event alone, or a list of events, has no paths.
	return on.Kind == yaml.MappingNode && on.Decode(&events) == nil &&
		len(events.PullRequest.Paths)+len(events.PullRequest.Ignore) != 0
}

// targets returns what a command that runs in dir makes in the repository, or nil if it is not one make of targets and settings
// alone.
func (w Workflows) targets(dir, command string) (all []string) {
	rest, is := strings.CutPrefix(expression.ReplaceAllString(command, "x"), "make ")
	if in := directory.FindStringSubmatch(rest); in != nil {
		dir, rest = path.Join(dir, in[1]), rest[len(in[0]):]
	}
	if path.Clean(dir) != path.Clean(w.Dir) {
		return nil
	}
	for is && rest != "" {
		one := word.FindString(rest)
		if one == "" {
			return nil
		}
		if rest = rest[len(one):]; !setting.MatchString(one) {
			all = append(all, strings.TrimSpace(one))
		}
	}
	return all
}

type makefile struct {
	needs  map[string][]string // the prerequisites of each target
	recipe string              // that of check
}

func parseMakefile(text string) makefile {
	m, of := makefile{needs: map[string][]string{}}, []string(nil)
	for line := range strings.Lines(folded.ReplaceAllString(text, " ")) {
		line = strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(line, "\t") {
			if slices.Contains(of, "check") {
				m.recipe += line + "\n"
			}
			continue
		}
		if found := rule.FindStringSubmatch(line); found != nil {
			of = strings.Fields(found[1])
			for _, target := range of {
				m.needs[target] = append(m.needs[target], strings.Fields(found[2])...)
			}
		}
	}
	return m
}

func (m makefile) reach(t testing.TB, target string, reached map[string]bool) {
	t.Helper()
	if reached[target] {
		return
	}
	reached[target] = true
	for _, one := range m.needs[target] {
		if strings.Contains(one, "$") {
			t.Errorf("the Makefile gives %s the prerequisite %s, whose value is not known here", target, one)
			continue
		}
		m.reach(t, one, reached)
	}
}
