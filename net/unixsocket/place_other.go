// SPDX-License-Identifier: BSD-3-Clause

//go:build !linux

package unixsocket

import (
	"os"
	"path/filepath"
)

// MaxPath is the longest path, in bytes, at which this package makes a socket on this system. The kernel allows a few more, but
// place first binds the socket under a longer name: MkdirTemp adds up to ten digits to ".a".
const MaxPath = kernelMax - len("/.a4294967295/s") + len("/s")

// link is os.Link. Tests replace it.
var link = os.Link

// own does nothing, because here the mode of a socket does not become the mode of its file. See place.
func own(int) error { return nil }

// place binds the socket in a directory that nobody else can enter, sets its mode, and only then links it at path. With a chmod
// at path itself, anyone could connect until then. Changing the umask would affect the whole process.
func place(path string, bind func(at string) error) error {
	tmp, err := os.MkdirTemp(filepath.Dir(path), ".a")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	at := filepath.Join(tmp, "s")
	if err := bind(at); err != nil {
		return err
	}
	if err := os.Chmod(at, 0o600); err != nil {
		return err
	}
	return link(at, path)
}
