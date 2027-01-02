// SPDX-License-Identifier: BSD-3-Clause

package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const version = "v0.0.0-0a1b2c3"

// put writes files below root, by their names.
func put(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func shell(t *testing.T, dir, script string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", "-euc", script)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GIT_") })
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", script, err, out)
	}
}

// lamp builds the example of this module as a release builds a program, but for the variables and arguments given.
func lamp(t *testing.T, stamp, env, args string) string {
	t.Helper()
	program := filepath.Join(t.TempDir(), "lamp")
	shell(t, "../..", "env CGO_ENABLED=0 GOFLAGS= GOWORK=off "+env+" go build -trimpath -ldflags '-X main.stamped="+stamp+"' "+
		args+" -o "+program+" ./examples/lamp")
	return program
}

// linked are the modules of the example.
var linked = []string{"github.com/danielgtaylor/huma/v2", "github.com/getsentry/sentry-go", "github.com/spf13/cobra",
	"github.com/spf13/pflag", "go.yaml.in/yaml/v3", "golang.org/x/sys", "golang.org/x/text"}

func listed(t *testing.T, modules ...string) string {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, map[string]string{"list": "# What may be linked.\n\n" + strings.Join(modules, "\n") + "\n"})
	return filepath.Join(dir, "list")
}

// misspelt builds the example with a -X that names no variable. What Go records of a build has the version all the same: in the
// flags, as there is no -trimpath, and as the commit of the program's own repository.
func misspelt(t *testing.T, env string) (program, commit string) {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, map[string]string{
		"go.mod":  "module example.org/m\n\ngo 1.27\n",
		"main.go": "package main\n\nfunc main() { println() }\n",
	})
	shell(t, dir, "git init -q && git add . && git -c user.name=n -c user.email=e@example.org commit -qm m")
	shell(t, dir, "git rev-parse HEAD >commit; env CGO_ENABLED=0 GOFLAGS= GOWORK=off "+env+
		" go build -buildvcs=true -ldflags '-X main.stampd="+version+"' -o program .")
	text, err := os.ReadFile(filepath.Join(dir, "commit"))
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "program"), string(text[:7])
}

// A test that runs from a hook of git gets variables that name the repository of the hook.
func TestRepositoryOfCaller(t *testing.T) {
	callers := filepath.Join(t.TempDir(), "callers")
	t.Setenv("GIT_DIR", callers)
	t.Setenv("GIT_INDEX_FILE", callers+".index")
	program, _ := misspelt(t, "")
	if _, err := os.Stat(filepath.Join(filepath.Dir(program), ".git", "index")); err != nil {
		t.Error(err)
	}
	if left, _ := filepath.Glob(callers + "*"); left != nil {
		t.Errorf("it wrote %v", left)
	}
}

func TestCheck(t *testing.T) {
	other := "arm64"
	if runtime.GOARCH == other {
		other = "amd64"
	}
	elsewhere := "GOARCH=" + other
	released := lamp(t, version, "", "")
	all, few := listed(t, linked...), listed(t, linked[1:]...)
	here, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	replaced := t.TempDir()
	shell(t, here, "cp go.mod go.sum "+replaced+"\nto=$(GOWORK=off go list -m -f '{{.Dir}}' github.com/spf13/pflag)\n"+
		"go mod edit -replace github.com/spf13/pflag=\"$to\" "+replaced+"/go.mod")
	workspace := t.TempDir()
	put(t, workspace, map[string]string{
		"go.work": "go 1.27\n\nuse (\n\t.\n\t" + here + "\n)\n",
		"go.mod":  "module example.org/m\n\ngo 1.27\n\nrequire github.com/sineferro/libhootl v0.0.0\n",
		"main.go": "package main\n\nimport _ \"github.com/sineferro/libhootl/clock\"\n\nfunc main() { print(\"\") }\n",
	})
	shell(t, workspace, "CGO_ENABLED=0 GOFLAGS= GOWORK=$PWD/go.work go build -o program .")
	unstamped, commit := misspelt(t, elsewhere)
	const (
		unlisted = "PROGRAM links github.com/danielgtaylor/huma/v2, which LIST does not list: " +
			"look at its licence and add the line, or stop using it"
		stale = ", which PROGRAM does not link: the line is stale, so remove it"
	)

	for name, c := range map[string]struct {
		program, version, list string
		want                   []string // the beginnings of the lines of the error. PROGRAM and LIST are those above
	}{
		"as it should be":      {released, version, all, nil},
		"for another computer": {lamp(t, version, elsewhere, ""), version, all, nil},
		"of another version": {released, "v0.0.0-3c2b1a0", all,
			[]string{"PROGRAM does not hold the version v0.0.0-3c2b1a0"}},
		"for another computer, with a version that is only in the flags of its build": {unstamped, version, listed(t),
			[]string{"PROGRAM does not hold the version " + version + ": look at the name in -X"}},
		"for another computer, with a version that is only the commit of its build": {unstamped, commit, listed(t),
			[]string{"PROGRAM does not hold the version " + commit + ": look at the name in -X"}},
		"no version": {released, "", all, []string{"the version to look for is empty: give what was stamped into PROGRAM"}},
		"with a part of its version": {released, "0a1b2c3", all,
			[]string{"PROGRAM prints the version " + version + ", want 0a1b2c3"}},
		"of a tree with changes, for another computer": {lamp(t, version+"-dirty", elsewhere, ""), version, all,
			[]string{"PROGRAM holds the version " + version + "-dirty"}},
		"with a build tag": {lamp(t, version, "", "-tags extra"), version, all,
			[]string{"PROGRAM was built with the tags extra"}},
		"with cgo": {lamp(t, version, "CGO_ENABLED=1", ""), version, all,
			[]string{"PROGRAM was built with cgo, so it needs the libraries of the computer that built it"}},
		"a module that is not listed": {released, version, few, []string{unlisted}},
		"a stale line": {released, version, listed(t, append([]string{"example.org/gone"}, linked...)...),
			[]string{"LIST lists example.org/gone" + stale}},
		"both, as for a module with a new path": {released, version,
			listed(t, append([]string{"github.com/danielgtaylor/huma"}, linked[1:]...)...),
			[]string{unlisted, "LIST lists github.com/danielgtaylor/huma" + stale}},
		"a module in place of another": {lamp(t, version, "", "-modfile "+replaced+"/go.mod"), version, all,
			[]string{"PROGRAM links github.com/spf13/pflag, which is replaced by /"}},
		"a module of a workspace": {filepath.Join(workspace, "program"), "main.main", listed(t, "github.com/sineferro/libhootl"),
			[]string{"PROGRAM links github.com/sineferro/libhootl from a workspace, and not from a release: build it with",
				"PROGRAM prints the version , want main.main"}},
		"no program of Go":   {"/bin/sh", version, all, []string{"PROGRAM: "}},
		"no program at all":  {"/none", version, all, []string{"open PROGRAM: no such file or directory"}},
		"no list of modules": {released, version, "/none", []string{"open LIST: no such file or directory"}},
	} {
		t.Run(name, func(t *testing.T) {
			err := Check(t.Context(), c.program, c.version, c.list)
			var got []string
			if err != nil {
				got = strings.Split(strings.NewReplacer(c.program, "PROGRAM", c.list, "LIST").Replace(err.Error()), "\n")
			}
			if len(got) != len(c.want) {
				t.Fatalf("%q, want %q", got, c.want)
			}
			for i := range got {
				if !strings.HasPrefix(got[i], c.want[i]) {
					t.Errorf("%q, want %q", got[i], c.want[i])
				}
			}
		})
	}
	t.Run("a name without a directory is no command of the PATH", func(t *testing.T) {
		t.Chdir(filepath.Dir(released))
		if err := Check(t.Context(), filepath.Base(released), version, all); err != nil {
			t.Error(err)
		}
	})
}
