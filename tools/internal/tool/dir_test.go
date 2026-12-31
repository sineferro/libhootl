// SPDX-License-Identifier: BSD-3-Clause

package tool

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

// unpack runs do on a directory named new, in a directory with a file named outside.
func unpack(t *testing.T, do func(d *Dir) error) (at string, err error) {
	t.Helper()
	in := t.TempDir()
	if err := os.WriteFile(filepath.Join(in, "outside"), []byte("as it was"), 0o600); err != nil {
		t.Fatal(err)
	}
	at = filepath.Join(in, "new")
	err = Unpack(t.Context(), at, do)
	if got := string(tooltest.Read(t, filepath.Join(in, "outside"))); got != "as it was" {
		t.Errorf("the file outside is %q", got)
	}
	want := 1
	if err == nil {
		want = 2
	}
	if all, err := os.ReadDir(in); err != nil || len(all) != want {
		t.Errorf("there are %v, %v", all, err)
	}
	return at, err
}

func text(s string) *strings.Reader { return strings.NewReader(s) }

func TestUnpack(t *testing.T) {
	at, err := unpack(t, func(d *Dir) error {
		return errors.Join(
			d.Mkdir(".", 0o700),
			d.Mkdir("usr", 0o500),
			d.File("usr/bin/a", 0o444|fs.ModeSetuid, text("a")), // its directory comes with it
			d.Symlink("usr/bin", "bin"),
			d.File("./bin/b", 0o600, text("b")), // through a link that stays inside
			d.Symlink("/anywhere", "/out"),
			d.File("twice", 0o600, text("first")),
			d.File("twice", 0o640, text("second")),
			d.File("one", 0o444, text("")),
			d.Link("one", "two"),
			d.Fill("one", text("both")),
			d.Link("one", "one"),
			d.Link("twice", "same"),
			d.File("twice", 0o600, text("third")), // which both names have then
			d.Symlink("usr", "lib"),
			d.Mkdir("lib", 0o750),
			d.File("lib/c", 0o600, text("c")),
			d.File("was", 0o600, text("a file")),
			d.Mkdir("was", 0o700),
			d.Mkdir("not", 0o700),
			d.File("not", 0o600, text("a file")),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]struct {
		mode fs.FileMode
		data string
	}{
		".": {fs.ModeDir | 0o755, ""}, "usr": {fs.ModeDir | 0o700, ""}, "usr/bin": {fs.ModeDir | 0o755, ""},
		"usr/bin/a": {0o444, "a"}, "usr/bin/b": {0o600, "b"}, "bin": {fs.ModeSymlink | 0o777, "usr/bin"},
		"out": {fs.ModeSymlink | 0o777, "/anywhere"}, "twice": {0o600, "third"}, "one": {0o444, "both"}, "two": {0o444, "both"},
		"same": {0o600, "third"}, "lib": {fs.ModeDir | 0o750, ""}, "lib/c": {0o600, "c"}, "was": {fs.ModeDir | 0o700, ""},
		"not": {0o600, "a file"},
	} {
		is, err := os.Lstat(filepath.Join(at, name))
		if err != nil {
			t.Error(err)
			continue
		}
		data := ""
		switch is.Mode().Type() {
		case 0:
			data = string(tooltest.Read(t, filepath.Join(at, name)))
		case fs.ModeSymlink:
			want.mode, data = is.Mode(), link(t, filepath.Join(at, name)) // some systems give links other modes
		}
		if is.Mode() != want.mode || data != want.data {
			t.Errorf("%s is %v with %q, want %v with %q", name, is.Mode(), data, want.mode, want.data)
		}
	}
}

func link(t *testing.T, at string) string {
	t.Helper()
	to, err := os.Readlink(at)
	if err != nil {
		t.Fatal(err)
	}
	return to
}

// What would be outside is refused as the fault of the image, and nothing is left.
func TestUnpackStaysInside(t *testing.T) {
	then := func(first, second error) error {
		if first != nil {
			return exitcode.Usagef("the first step failed: %v", first)
		}
		return second
	}
	put := func(d *Dir, name string) error { return d.File(name, 0o600, text("x")) }
	for name, do := range map[string]func(d *Dir) error{
		"a file above":              func(d *Dir) error { return put(d, "../outside") },
		"a file above, on the way":  func(d *Dir) error { return put(d, "a/../../outside") },
		"a directory above":         func(d *Dir) error { return d.Mkdir("..", 0o700) },
		"a link above":              func(d *Dir) error { return d.Symlink("x", "../link") },
		"a name for what is above":  func(d *Dir) error { return d.Link("../outside", "in") },
		"through a link":            func(d *Dir) error { return then(d.Symlink("..", "up"), put(d, "up/outside")) },
		"a directory by a link":     func(d *Dir) error { return then(d.Symlink("..", "up"), d.Mkdir("up/new2", 0o700)) },
		"through a link from /":     func(d *Dir) error { return then(d.Symlink("/", "all"), put(d, "all/tmp/x")) },
		"a name through a link":     func(d *Dir) error { return then(d.Symlink("..", "up"), d.Link("up/outside", "in")) },
		"filled through a link":     func(d *Dir) error { return then(d.Symlink("../outside", "in"), d.Fill("in", text("x"))) },
		"the root as a file":        func(d *Dir) error { return put(d, "/") },
		"a directory that has some": func(d *Dir) error { return then(put(d, "a/b"), put(d, "a")) },
		"below a file":              func(d *Dir) error { return then(put(d, "a"), put(d, "a/b")) },
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := unpack(t, do); exitcode.Of(coded(err)) != exitcode.Findings {
				t.Errorf("it gave %v", err)
			}
		})
	}
}

// Whose directory has no entry before it is told, once for each and also below one that is told.
func TestUnpackTellsOrphans(t *testing.T) {
	_, err := unpack(t, func(d *Dir) error {
		err := errors.Join(d.Mkdir("a", 0o700), d.File("a/there", 0o600, text("")), d.File("b/c/f", 0o600, text("")),
			d.File("b/g", 0o600, text("")), d.Mkdir("b/c", 0o700), d.Symlink("x", "b/c/l"), d.Mkdir("b", 0o700),
			d.File("b/there", 0o600, text("")), d.Symlink("a", "l"), d.File("l/there2", 0o600, text("")))
		if want := []string{"b/c/f", "b/g", "b/c", "b/c/l"}; !slices.Equal(d.Orphans, want) {
			t.Errorf("it tells %v, want %v", d.Orphans, want)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
}

// A file that a link stands for is replaced, and not what the link leads to.
func TestUnpackReplacesALink(t *testing.T) {
	at, err := unpack(t, func(d *Dir) error {
		return errors.Join(d.Symlink("../outside", "a"), d.File("a", 0o600, text("inside")))
	})
	if err != nil || string(tooltest.Read(t, filepath.Join(at, "a"))) != "inside" {
		t.Errorf("it gave %v", err)
	}
}

func TestUnpackLimit(t *testing.T) {
	_, err := unpack(t, func(d *Dir) error {
		d.left = 5
		return errors.Join(d.File("a", 0o600, text("123")), d.File("b", 0o600, text("123")))
	})
	if err == nil {
		t.Error("it wrote more than the limit")
	}
	if _, err := unpack(t, func(d *Dir) error { d.left = 3; return d.File("a", 0o600, text("123")) }); err != nil {
		t.Errorf("as much as the limit: %v", err)
	}
}

func TestUnpackRefusesWhatIsThere(t *testing.T) {
	err := Unpack(t.Context(), t.TempDir(), func(*Dir) error { t.Error("it began"); return nil })
	if exitcode.Of(coded(err)) != exitcode.Usage {
		t.Error(err)
	}
	full := &fs.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}
	if exitcode.Of(coded(theirs(full))) != exitcode.Usage {
		t.Error("a full disk is not the fault of the image")
	}
}
