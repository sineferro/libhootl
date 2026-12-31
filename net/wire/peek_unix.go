// SPDX-License-Identifier: BSD-3-Clause

//go:build unix

package wire

import "syscall"

// peek looks for a byte that has arrived at a socket, and leaves it there. If there is none, it returns EAGAIN and does not wait.
func peek(fd uintptr) error {
	_, _, err := syscall.Recvfrom(int(fd), make([]byte, 1), syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
	return err
}
