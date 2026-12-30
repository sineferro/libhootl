// SPDX-License-Identifier: BSD-3-Clause

//go:build !linux

package unixsocket

import (
	"os"
	"path/filepath"
	"testing"
)

// Before the socket is linked at its path, it has its final mode and is in a directory that only its owner can enter.
func TestSocketLinkedOnceItsOwners(t *testing.T) {
	dir := socketDir(t)
	must(t, os.Chmod(dir, 0o755))
	linked := 0
	link = func(at, path string) error {
		fi, err := os.Stat(at)
		must(t, err)
		in, err := os.Stat(filepath.Dir(at))
		must(t, err)
		if fi.Mode().Perm() != 0o600 || in.Mode().Perm()&0o077 != 0 {
			t.Errorf("the socket was linked as %v, from a directory of mode %v", fi.Mode(), in.Mode())
		}
		linked++
		return os.Link(at, path)
	}
	t.Cleanup(func() { link = os.Link })
	ln, err := Listen(filepath.Join(dir, "a.sock"))
	must(t, err)
	must(t, ln.Close())
	if linked != 1 {
		t.Errorf("the socket was linked %d times, want once", linked)
	}
}
