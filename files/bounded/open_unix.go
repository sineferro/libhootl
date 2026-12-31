// SPDX-License-Identifier: BSD-3-Clause

//go:build unix

package bounded

import "syscall"

// atOnce makes an open return at once, also that of a pipe that nobody writes to.
const atOnce = syscall.O_NONBLOCK
