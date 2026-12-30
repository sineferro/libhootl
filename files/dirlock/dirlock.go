// SPDX-License-Identifier: BSD-3-Clause

// Package dirlock locks a directory, so that only one program at a time uses it.
//
// A program usually keeps the lock for as long as it runs, so this package never waits for one. If the directory is locked, it
// returns ErrHeld at once. The lock leaves no file behind. It stops only programs that ask for the lock too.
package dirlock

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
)

// ErrHeld says that the directory is locked by another program, or by another part of this one.
var ErrHeld = errors.New("in use by another")

// Held is a locked directory. The lock ends with Close or when the program ends, even if it is killed. Programs that this one
// starts do not inherit the lock. If the directory is renamed, it stays locked.
type Held struct{ let func() error }

// Close releases the lock. Later calls do nothing.
func (h *Held) Close() error { return h.let() }

// Lock locks dir for this caller alone. If somebody else has it locked, the error wraps ErrHeld. Any other error is about the
// directory: it does not exist, cannot be read, or is on a file system without such locks.
func Lock(dir string) (*Held, error) { return take(dir, syscall.LOCK_EX) }

// Share locks dir for reading. Any number of callers can share a directory, and nobody can Lock it meanwhile.
func Share(dir string) (*Held, error) { return take(dir, syscall.LOCK_SH) }

// flock is the system call. Tests replace it with one that fails.
var flock = syscall.Flock

func take(dir string, how int) (*Held, error) {
	// An *os.File would close itself, and so release the lock, once nobody refers to it.
	fd, err := retried(func() (int, error) {
		return syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	if _, err := retried(func() (int, error) { return 0, flock(fd, how|syscall.LOCK_NB) }); err != nil {
		syscall.Close(fd)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%s: %w", dir, ErrHeld)
		}
		return nil, &os.PathError{Op: "lock", Path: dir, Err: err}
	}
	return &Held{sync.OnceValue(func() error {
		// Closing alone is not enough. A child that was forked just now still has the descriptor, and so the lock, until it
		// executes its program.
		return errors.Join(flock(fd, syscall.LOCK_UN), syscall.Close(fd))
	})}, nil
}

func retried(call func() (int, error)) (n int, err error) {
	for {
		if n, err = call(); err != syscall.EINTR {
			return n, err
		}
	}
}
