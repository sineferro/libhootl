// SPDX-License-Identifier: BSD-3-Clause

// Package tooltest runs a program of this module within its test.
package tooltest

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
)

// OK runs a command line that has to end with 0, and returns what it prints.
func OK(t *testing.T, root *cobra.Command, args ...string) string {
	t.Helper()
	var out, errs bytes.Buffer
	if code := program.Run(t.Context(), root, args, &out, &errs); code != exitcode.Done {
		t.Fatalf("%v ended with %d: %s", args, code, errs.String())
	}
	return out.String()
}

// Fails runs a command line that has to end with code, prints nothing on its standard output, and returns what it says.
func Fails(t *testing.T, code exitcode.Code, root *cobra.Command, args ...string) string {
	t.Helper()
	var out, errs bytes.Buffer
	if got := program.Run(t.Context(), root, args, &out, &errs); got != code || out.Len() > 0 {
		t.Fatalf("%v ended with %d, want %d. It printed %q, and said: %s", args, got, code, out.String(), errs.String())
	}
	return errs.String()
}

// File makes a file with these bytes, in a directory of its own, and returns its path.
func File(t *testing.T, b []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "image")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Read returns the bytes of a file.
func Read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// NotThere fails the test if there is a file at path.
func NotThere(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("there is a file %s, or this error: %v", path, err)
	}
}

// Says is OK for a command that prints nothing, and returns what it says on the standard error.
func Says(t *testing.T, root *cobra.Command, args ...string) string {
	t.Helper()
	return Fails(t, exitcode.Done, root, args...)
}

// ending is a context that ends when it was asked a number of times whether it has.
type ending struct {
	context.Context
	left int
}

func (e *ending) Err() error {
	if e.left--; e.left < 0 {
		return context.Canceled
	}
	return nil
}

// Interrupted runs a command line again and again, and has a signal come a little later each time: before the program does
// anything, then between its first two steps, and so on, until it is done before the signal. Each run but the last has to end
// with 130, and to leave what is in dir as it was. There the command has its image, and what it writes.
func Interrupted(t *testing.T, root func() *cobra.Command, dir string, args ...string) {
	t.Helper()
	before := files(t, dir)
	for n := 0; ; n++ {
		var out, errs bytes.Buffer
		code := program.Run(&ending{t.Context(), n}, root(), args, &out, &errs)
		if code == exitcode.Done && n > 0 {
			return
		}
		if code != exitcode.Interrupted {
			t.Fatalf("%v, interrupted after %d steps, ended with %d: %s", args, n, code, errs.String())
		}
		if after := files(t, dir); !reflect.DeepEqual(after, before) {
			t.Fatalf("%v, interrupted after %d steps, left %d files in place of %d, or changed one",
				args, n, len(after), len(before))
		}
	}
}

// files returns what the files below dir have.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	all := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			all[path] = ""
			return err
		}
		all[path] = string(Read(t, path))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}
