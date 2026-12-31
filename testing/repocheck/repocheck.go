// SPDX-License-Identifier: BSD-3-Clause

// Package repocheck checks rules of a repository that no compiler knows: every link in its pages leads somewhere, every page can
// be found, packages import only what they may, every source file names its licence, and make check runs what GitHub does.
//
// Call it from a test at the root of the repository, and choose the checks that you want:
//
//	func TestRepository(t *testing.T) {
//		r := repocheck.Open(t, ".")
//		r.SPDX(t, "Apache-2.0")
//		r.Links(t)
//		r.Layers(t, layers)
//		r.Workflows(t, workflows)
//	}
//
// A failure names the file and the line. A check also fails if it finds nothing to check, or if you gave it an exception that
// nothing needs.
package repocheck

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Repo is a repository. Open makes one.
type Repo struct {
	root   string
	files  []string        // regular files, sorted
	there  map[string]bool // what a link may lead to: the files, anything else that git lists, and the directories of all
	others []string
}

// Open lists the files at root that git tracks, or would track after git add. If there is no .git, as in an unpacked source
// archive, it lists all files. It fails the test if git fails or there are no files. others are files or directories that
// somebody else wrote. The checks skip them, but a link may lead to one.
func Open(t testing.TB, root string, others ...string) *Repo {
	t.Helper()
	names, err := list(root)
	if err != nil {
		t.Fatalf("cannot list the files of %s: %v", root, err)
	}
	r := &Repo{root: root, there: map[string]bool{}, others: others}
	slices.Sort(names)
	for _, name := range slices.Compact(names) { // git names a file in conflict once for each side
		info, err := os.Lstat(r.at(name))
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted, and git has not heard of it
		}
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().IsRegular() {
			r.files = append(r.files, name)
		}
		for at := name; !r.there[at]; at = path.Dir(at) {
			r.there[at] = true
		}
	}
	if len(r.files) == 0 {
		t.Fatalf("there is no file in %s", root)
	}
	r.unused(t, others, "is not there")
	return r
}

// Files returns the paths of all regular files from the root, sorted. The files of others are included.
func (r *Repo) Files() []string { return slices.Clone(r.files) }

func list(root string) (names []string, err error) {
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		return listed(root)
	}
	err = filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, err := filepath.Rel(root, file)
		names = append(names, name)
		return err
	})
	return names, err
}

func listed(root string) ([]string, error) {
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = root
	// A hook of git names its repository so, and the tests that it runs may be of another.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX"}, name)
	})
	out, err := cmd.Output()
	if exit, failed := errors.AsType[*exec.ExitError](err); failed {
		return nil, errors.New("git: " + string(bytes.TrimSpace(exit.Stderr)))
	}
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), err
}

func (r *Repo) at(name string) string { return filepath.Join(r.root, filepath.FromSlash(name)) }

func (r *Repo) read(t testing.TB, name string) []byte {
	t.Helper()
	text, err := os.ReadFile(r.at(name))
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// ours returns the files that the checks are for.
func (r *Repo) ours() []string {
	return slices.DeleteFunc(r.Files(), func(name string) bool { return within(name, r.others) })
}

// within reports whether name is one of these files or is in one of these directories.
func within(name string, of []string) bool {
	return slices.ContainsFunc(of, func(one string) bool { return under(name, strings.TrimSuffix(one, "/")) })
}

func under(name, dir string) bool { return name == dir || strings.HasPrefix(name, dir+"/") }

// unused fails the test for an exception that no file needs.
func (r *Repo) unused(t testing.TB, exceptions []string, why string) {
	t.Helper()
	for _, one := range exceptions {
		if !slices.ContainsFunc(r.files, func(name string) bool { return within(name, []string{one}) }) {
			t.Errorf("%s is an exception, and %s", one, why)
		}
	}
}
