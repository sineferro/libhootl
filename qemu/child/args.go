// SPDX-License-Identifier: BSD-3-Clause

package child

import "strconv"

// Streams returns the arguments that tell QEMU of MonitorFD and ConsoleFD: its monitor on the one, and its first serial port
// on the other.
func Streams() []string {
	return []string{
		"-chardev", "socket,id=qmp,fd=" + strconv.Itoa(MonitorFD), "-object", "monitor-qmp,id=mon0,chardev=qmp",
		"-chardev", "socket,id=con,fd=" + strconv.Itoa(ConsoleFD), "-serial", "chardev:con",
	}
}

// Accelerators returns the value for QEMU's -machine accel= on a computer of goos and goarch, for a guest of the architecture
// guest, which is named as a GOARCH: the best first, and software emulation, tcg, last. A guest of another architecture than
// the computer's has tcg alone.
func Accelerators(goos, goarch, guest string) string {
	if goarch == guest {
		switch goos {
		case "linux":
			return "kvm:tcg"
		case "darwin":
			return "hvf:tcg"
		}
	}
	return "tcg"
}
