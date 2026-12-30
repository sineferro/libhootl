// SPDX-License-Identifier: BSD-3-Clause

package dirlock

import (
	"errors"
	"syscall"
	"testing"
)

// A file system without locks is not reported as ErrHeld, and a call that a signal interrupted is repeated.
func TestLockThatFails(t *testing.T) {
	var opened int
	answers := []error{syscall.EINTR, syscall.ENOLCK}
	flock = func(fd, _ int) error {
		opened = fd
		err := answers[0]
		answers = answers[1:]
		return err
	}
	t.Cleanup(func() { flock = syscall.Flock })
	if h, err := Lock(t.TempDir()); h != nil || !errors.Is(err, syscall.ENOLCK) || errors.Is(err, ErrHeld) {
		t.Errorf("Lock = %v, %v, want what is wrong with the file system", h, err)
	}
	if err := syscall.Close(opened); err == nil {
		t.Error("the directory is open still")
	}
}
