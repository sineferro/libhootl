// SPDX-License-Identifier: BSD-3-Clause

//go:build unix

package wholefile

import (
	"os"
	"syscall"
)

// atOnce makes an open return at once, also that of a pipe that nobody reads.
const atOnce = syscall.O_NONBLOCK

func lock(f *os.File) error {
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != syscall.EINTR {
			return err
		}
	}
}
