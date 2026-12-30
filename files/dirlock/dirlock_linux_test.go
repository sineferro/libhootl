// SPDX-License-Identifier: BSD-3-Clause

package dirlock_test

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/files/dirlock"
)

// descriptors returns the descriptors that have dir open.
func descriptors(t *testing.T, dir string) (fds []int) {
	t.Helper()
	all, err := os.ReadDir("/proc/self/fd")
	must(t, err)
	for _, e := range all {
		if to, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name())); err == nil && to == dir {
			fd, err := strconv.Atoi(e.Name())
			must(t, err)
			fds = append(fds, fd)
		}
	}
	return fds
}

// Between fork and exec, a child has a copy of every descriptor, and other goroutines may start children at any time.
func TestLetGoThoughAChildHasACopy(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	held, err := dirlock.Lock(dir)
	must(t, err)
	if _, err := dirlock.Lock(dir); !errors.Is(err, dirlock.ErrHeld) {
		t.Fatal(err)
	}
	fds := descriptors(t, dir)
	if len(fds) != 1 {
		t.Fatalf("%d descriptors have the directory open, want that of the one who has it", len(fds))
	}
	fd := fds[0]
	flags, _, no := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
	if no != 0 || flags&syscall.FD_CLOEXEC == 0 {
		t.Errorf("a program that is started has the descriptor too: flags %#x, %v", flags, no)
	}
	copied, err := syscall.Dup(fd)
	must(t, err)
	defer syscall.Close(copied)
	must(t, held.Close())
	if fds := descriptors(t, dir); len(fds) != 1 || fds[0] != copied {
		t.Errorf("descriptors %v have the directory open once it was let go, want the copy alone", fds)
	}
	again, err := dirlock.Lock(dir)
	if err != nil {
		t.Fatalf("a directory that was let go is refused: %v", err)
	}
	must(t, again.Close())
}
