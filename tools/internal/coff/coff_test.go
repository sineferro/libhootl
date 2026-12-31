// SPDX-License-Identifier: BSD-3-Clause

package coff

import "testing"

func TestNames(t *testing.T) {
	for _, c := range [][2]string{{Machine(0x8664), "x86_64"}, {Machine(0xaa64), "aarch64"}, {Machine(0x1234), "machine 0x1234"},
		{Subsystem(11), "UEFI driver"}, {Subsystem(99), "subsystem 99"}} {
		if c[0] != c[1] {
			t.Errorf("it is %q, want %q", c[0], c[1])
		}
	}
}
