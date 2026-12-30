// SPDX-License-Identifier: BSD-3-Clause

package unixsocket

import "syscall"

// MaxPath is the longest path, in bytes, at which this package makes a socket on this system.
const MaxPath = kernelMax

// own runs before the bind, because Linux gives the socket's file the mode that the socket has at that moment. With a chmod after
// the bind, anyone could connect until then. Changing the umask would affect the whole process.
func own(fd int) error { return syscall.Fchmod(fd, 0o600) }

func place(path string, bind func(at string) error) error { return bind(path) }
