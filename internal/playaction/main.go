// SPDX-License-Identifier: BSD-3-Clause

// Command playaction runs an action of GitHub on this computer as GitHub's runner would, for the tests of the actions here and in
// the projects whose actions use one of them. It knows actions in JavaScript and composite ones, nested too, and refuses what it
// does not know.
//
//	playaction start [-use ACTION=DIR]... RECORD DIR [INPUT=VALUE]...
//	playaction end RECORD
//
// Start runs the action of the directory DIR. A nested action comes from the directory that -use gives for it. The
// outputs go to the file RECORD.out, as NAME=VALUE, and what the end needs to RECORD.
// End runs what the actions have for the end of the job, the last one first.
//
// The variables RUNNER_TEMP and GITHUB_WORKSPACE have to be set. What an action prints is not masked.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

type action struct {
	Inputs map[string]struct {
		Description, Default string
		Required             bool
	}
	Outputs map[string]struct{ Description, Value string }
	Runs    struct {
		Using, Main, Post string
		Steps             []struct {
			Name, ID, Uses, Run, Shell string
			Env, With                  map[string]string
			If                         yaml.Node
		}
	}
}

// post is a run at the end of the job.
type post struct {
	Script string
	Env    []string
}

type player struct {
	from  map[string]string // the directory of each action that is not used by its path
	posts []post
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "playaction:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 2 && args[0] == "end" {
		return end(args[1])
	}
	if len(args) == 0 || args[0] != "start" {
		return errors.New("give start or end")
	}
	p := player{from: map[string]string{}}
	flags := flag.NewFlagSet("start", flag.ContinueOnError)
	flags.Func("use", "ACTION=DIR", func(s string) error {
		name, dir, ok := strings.Cut(s, "=")
		if !ok {
			return errors.New("not ACTION=DIR")
		}
		p.from[name] = dir
		return nil
	})
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() < 2 {
		return errors.New("give a RECORD and a DIR")
	}
	record, dir, with := flags.Arg(0), flags.Arg(1), map[string]string{}
	for _, one := range flags.Args()[2:] {
		name, value, ok := strings.Cut(one, "=")
		if !ok {
			return fmt.Errorf("%s is not INPUT=VALUE", one)
		}
		with[name] = value
	}
	outputs, failed := p.play(dir, with, "", nil)
	var text strings.Builder
	for _, name := range slices.Sorted(maps.Keys(outputs)) {
		fmt.Fprintf(&text, "%s=%s\n", name, outputs[name])
	}
	posts, err := json.Marshal(p.posts)
	return errors.Join(failed, err, os.WriteFile(record, posts, 0o600),
		os.WriteFile(record+".out", []byte(text.String()), 0o600))
}

// end runs every post, also after one that failed, as their condition is always().
func end(record string) error {
	text, err := os.ReadFile(record) //nolint:gosec // the caller names it
	if err != nil {
		return err
	}
	var posts []post
	if err := json.Unmarshal(text, &posts); err != nil {
		return err
	}
	var failed error
	for _, one := range slices.Backward(posts) {
		failed = errors.Join(failed, execute(one.Env, "node", one.Script))
	}
	return failed
}

// play runs one action, and returns its outputs also if it failed. Outer is the directory of the composite action that it is
// nested in, whose path GitHub gives to both.
func (p *player) play(dir string, with map[string]string, outer string, env []string) (map[string]string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	text, err := os.ReadFile(filepath.Join(dir, "action.yml"))
	if err != nil {
		return nil, err
	}
	var a action
	if err := yaml.Unmarshal(text, &a); err != nil {
		return nil, err
	}
	inputs := map[string]string{}
	for name, input := range a.Inputs {
		inputs[name] = input.Default
	}
	for name, value := range with {
		if _, ok := a.Inputs[name]; !ok {
			return nil, fmt.Errorf("%s has no input %s", dir, name)
		}
		inputs[name] = value
	}
	if strings.HasPrefix(a.Runs.Using, "node") {
		return p.script(dir, a, inputs, outer, env)
	}
	if a.Runs.Using != "composite" {
		return nil, fmt.Errorf("%s runs by %q, which is not known here", dir, a.Runs.Using)
	}
	return p.composite(dir, a, inputs, env)
}

func (p *player) script(dir string, a action, inputs map[string]string, outer string, env []string) (map[string]string, error) {
	env = append(slices.Clone(env), "GITHUB_ACTION_PATH="+outer)
	for name, value := range inputs {
		env = append(env, "INPUT_"+strings.ToUpper(strings.ReplaceAll(name, " ", "_"))+"="+value)
	}
	outputs, state, failed := step(env, "node", filepath.Join(dir, a.Runs.Main))
	if a.Runs.Post != "" {
		for name, value := range state {
			env = append(env, "STATE_"+name+"="+value)
		}
		p.posts = append(p.posts, post{filepath.Join(dir, a.Runs.Post), env})
	}
	return outputs, failed
}

func (p *player) composite(dir string, a action, inputs map[string]string, env []string) (map[string]string, error) {
	steps := map[string]map[string]string{}
	var failed error
	for i, s := range a.Runs.Steps {
		if !s.If.IsZero() {
			return nil, fmt.Errorf("%s: step %d has an if, which is not known here", dir, i+1)
		}
		// What a step sees of a step that failed or did not run is empty.
		if s.ID != "" {
			steps[s.ID] = nil
		}
		if failed != nil {
			continue
		}
		values, err := expandAll(s.Env, inputs, steps, dir)
		if err != nil {
			return nil, err
		}
		environment := slices.Clone(env)
		for name, value := range values {
			environment = append(environment, name+"="+value)
		}
		var outputs map[string]string
		switch {
		case s.Run != "" && s.Shell == "bash":
			command, err := expand(s.Run, inputs, steps, dir)
			if err != nil {
				return nil, err
			}
			outputs, _, failed = step(append(environment, "GITHUB_ACTION_PATH="+dir), "bash", "--noprofile", "--norc", "-e",
				"-o", "pipefail", "-c", command)
		case s.Uses != "":
			name, ref, _ := strings.Cut(s.Uses, "@")
			from, ok := p.from[name]
			if !ok || ref == "" {
				return nil, fmt.Errorf("%s uses %s, and -use gives no directory for it", dir, s.Uses)
			}
			with, err := expandAll(s.With, inputs, steps, dir)
			if err != nil {
				return nil, err
			}
			outputs, failed = p.play(from, with, dir, environment)
		default:
			return nil, fmt.Errorf("%s: step %d is neither a command of bash nor an action", dir, i+1)
		}
		if s.ID != "" {
			steps[s.ID] = outputs
		}
	}
	outputs := map[string]string{}
	for name, output := range a.Outputs {
		value, err := expand(output.Value, inputs, steps, dir)
		if err != nil {
			return nil, err
		}
		outputs[name] = value
	}
	return outputs, failed
}

func expandAll(all, inputs map[string]string, steps map[string]map[string]string, dir string) (map[string]string, error) {
	out := map[string]string{}
	for name, value := range all {
		var err error
		if out[name], err = expand(value, inputs, steps, dir); err != nil {
			return nil, err
		}
	}
	return out, nil
}

var (
	expression = regexp.MustCompile(`\$\{\{ *(.*?) *\}\}`)
	output     = regexp.MustCompile(`^steps\.([\w-]+)\.outputs\.([\w-]+)$`)
)

// expand puts in the values of the expressions in s. GitHub takes a name that is not there for empty. Here it is an error, if it
// is not that of an output.
func expand(s string, inputs map[string]string, steps map[string]map[string]string, dir string) (string, error) {
	var failed error
	return expression.ReplaceAllStringFunc(s, func(whole string) string {
		name := expression.FindStringSubmatch(whole)[1]
		if name == "github.action_path" {
			return dir
		}
		if input, ok := strings.CutPrefix(name, "inputs."); ok {
			if value, there := inputs[input]; there {
				return value
			}
		}
		if of := output.FindStringSubmatch(name); of != nil {
			if outputs, there := steps[of[1]]; there {
				return outputs[of[2]]
			}
		}
		failed = errors.Join(failed, fmt.Errorf("%s: %s is not known here", dir, whole))
		return ""
	}), failed
}

// step runs a program with the files that GitHub gives to a step, and returns the outputs and the state that it wrote there.
func step(env []string, program string, args ...string) (outputs, state map[string]string, failed error) {
	dir, err := os.MkdirTemp("", "playaction-")
	if err != nil {
		return nil, nil, err
	}
	defer func() { failed = errors.Join(failed, os.RemoveAll(dir)) }()
	files := []string{filepath.Join(dir, "output"), filepath.Join(dir, "state")}
	for _, file := range files {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			return nil, nil, err
		}
	}
	failed = execute(append(slices.Clone(env), "GITHUB_OUTPUT="+files[0], "GITHUB_STATE="+files[1]), program, args...)
	var wrote [2]map[string]string
	for i, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			return nil, nil, err
		}
		wrote[i] = map[string]string{}
		for line := range strings.Lines(string(text)) {
			name, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
			if !ok || strings.Contains(name, "<<") {
				return nil, nil, errors.New("a step wrote a line that is not NAME=VALUE")
			}
			wrote[i][name] = value
		}
	}
	return wrote[0], wrote[1], failed
}

// execute runs a program with env over the environment of this one, less what GitHub sets for each action anew.
func execute(env []string, program string, args ...string) error {
	c := exec.Command(program, args...) //nolint:gosec // it is there to run what the action says
	c.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GITHUB_ACTION_") || strings.HasPrefix(kv, "INPUT_") || strings.HasPrefix(kv, "STATE_")
	}), env...)
	c.Dir = os.Getenv("GITHUB_WORKSPACE")
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	return c.Run()
}
