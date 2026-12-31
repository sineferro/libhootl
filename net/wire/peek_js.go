// SPDX-License-Identifier: BSD-3-Clause

package wire

import "syscall"

// peek finds nothing: a connection in a browser has no socket, and one without counts as alive.
func peek(uintptr) error { return syscall.EAGAIN }
