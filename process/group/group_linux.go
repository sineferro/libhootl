// SPDX-License-Identifier: BSD-3-Clause

package group

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func tether(attr *syscall.SysProcAttr) { attr.Pdeathsig = syscall.SIGKILL }

// watcher tells when a child has ended, but does not reap it. The process ID stays reserved until somebody reaps the child.
type watcher struct{}

func newWatcher() (watcher, error) { return watcher{}, nil }

func (watcher) close() {}

func (watcher) ended(pid int) error {
	for {
		if err := unix.Waitid(unix.P_PID, pid, nil, unix.WEXITED|unix.WNOWAIT, nil); err != unix.EINTR {
			return err
		}
	}
}
