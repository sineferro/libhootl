// SPDX-License-Identifier: BSD-3-Clause

//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package group

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func tether(*syscall.SysProcAttr) {}

// watcher tells when a child has ended, but does not reap it. The process ID stays reserved until somebody reaps the child.
type watcher struct{ queue int }

func newWatcher() (watcher, error) {
	syscall.ForkLock.RLock() // so that a program that is started just now does not inherit the queue
	defer syscall.ForkLock.RUnlock()
	queue, err := unix.Kqueue()
	if err == nil {
		unix.CloseOnExec(queue)
	}
	return watcher{queue}, err
}

func (w watcher) close() { _ = unix.Close(w.queue) }

func (w watcher) ended(pid int) error {
	asked, told := make([]unix.Kevent_t, 1), make([]unix.Kevent_t, 1)
	unix.SetKevent(&asked[0], pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	asked[0].Fflags = unix.NOTE_EXIT
	for {
		_, err := unix.Kevent(w.queue, asked, told, nil)
		if err != unix.EINTR {
			// Kevent reports ESRCH in told where a child has ended before it is watched, and also where somebody else has reaped
			// it by then. No call that all these systems share tells the two apart, so both count as the end of the child. The
			// second needs a caller who waits for every child, at the very start of this one: Start says not to wait for it.
			return err
		}
	}
}
