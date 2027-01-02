// SPDX-License-Identifier: BSD-3-Clause

//go:build !linux

package watch

// memoryKills is known on Linux only.
func memoryKills() uint64 { return 0 }
