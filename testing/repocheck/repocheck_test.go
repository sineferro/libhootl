// SPDX-License-Identifier: BSD-3-Clause

package repocheck_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/testing/repocheck"
)

// told is a test that keeps what it is told is wrong.
type told struct {
	testing.TB
	wrong []string
}

func (*told) Helper()                     {}
func (r *told) Error(args ...any)         { r.wrong = append(r.wrong, fmt.Sprint(args...)) }
func (r *told) Errorf(f string, a ...any) { r.wrong = append(r.wrong, fmt.Sprintf(f, a...)) }
func (r *told) Fatal(args ...any)         { r.Error(args...); runtime.Goexit() }
func (r *told) Fatalf(f string, a ...any) { r.Errorf(f, a...); runtime.Goexit() }

// wrongs is what check finds wrong, in order.
func wrongs(t *testing.T, check func(t testing.TB)) []string {
	t.Helper()
	r, over := &told{TB: t}, make(chan struct{})
	go func() { defer close(over); check(r) }()
	<-over
	slices.Sort(r.wrong)
	return r.wrong
}

func wants(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("told\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
	}
}

// tree is a directory with these files, by name and text.
func tree(t testing.TB, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		at := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func git(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_DIR=.git", "GIT_WORK_TREE=.", "GIT_INDEX_FILE=.git/index") // a hook has its own
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

func TestOpen(t *testing.T) {
	files := map[string]string{".gitignore": "bin/\n", "a.go": "", "bin/b.go": "", "d/new file.go": "", "c.go": ""}
	t.Run("in a repository the files are those that git tracks or would track", func(t *testing.T) {
		root := tree(t, files)
		git(t, root, "init", "-q")
		git(t, root, "add", "a.go", "c.go")
		if err := os.Remove(filepath.Join(root, "c.go")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("d", filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GIT_DIR", "/nowhere") // as a hook of another repository has it
		wants(t, repocheck.Open(t, root).Files(), ".gitignore", "a.go", "d/new file.go")
	})
	t.Run("in an unpacked archive the files are all there are", func(t *testing.T) {
		wants(t, repocheck.Open(t, tree(t, files)).Files(), ".gitignore", "a.go", "bin/b.go", "c.go", "d/new file.go")
	})
	t.Run("where git fails the test does", func(t *testing.T) {
		root := tree(t, map[string]string{"a.go": "", ".git": "gitdir: /nowhere\n"})
		got := wrongs(t, func(t testing.TB) { repocheck.Open(t, root) })
		if len(got) != 1 || !strings.Contains(got[0], "cannot list the files of "+root+": git: fatal: ") {
			t.Errorf("told %q", got)
		}
	})
	t.Run("where git lists nothing the test fails", func(t *testing.T) {
		root := t.TempDir()
		git(t, root, "init", "-q")
		wants(t, wrongs(t, func(t testing.TB) { repocheck.Open(t, root) }), "there is no file in "+root)
	})
	t.Run("files of others that are not there are told of", func(t *testing.T) {
		root := tree(t, map[string]string{"theirs/a.go": "", "b.go": ""})
		wants(t, wrongs(t, func(t testing.TB) { repocheck.Open(t, root, "theirs/", "b.go", "the", "gone") }),
			"gone is an exception, and is not there", "the is an exception, and is not there")
	})
}
