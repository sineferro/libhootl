// SPDX-License-Identifier: BSD-3-Clause

// Package coff has the words for the numbers in the head of a PE file.
package coff

import (
	"debug/pe"
	"fmt"
)

var machines = map[uint16]string{
	pe.IMAGE_FILE_MACHINE_I386: "386", pe.IMAGE_FILE_MACHINE_AMD64: "x86_64", pe.IMAGE_FILE_MACHINE_ARM: "arm",
	pe.IMAGE_FILE_MACHINE_THUMB: "arm", pe.IMAGE_FILE_MACHINE_ARMNT: "arm", pe.IMAGE_FILE_MACHINE_ARM64: "aarch64",
	pe.IMAGE_FILE_MACHINE_IA64: "ia64", pe.IMAGE_FILE_MACHINE_EBC: "EFI byte code", pe.IMAGE_FILE_MACHINE_RISCV32: "riscv32",
	pe.IMAGE_FILE_MACHINE_RISCV64: "riscv64", pe.IMAGE_FILE_MACHINE_LOONGARCH64: "loongarch64",
}

// Machine returns the processor that a file is for.
func Machine(n uint16) string {
	if name := machines[n]; name != "" {
		return name
	}
	return fmt.Sprintf("machine 0x%x", n)
}

var subsystems = map[uint16]string{
	pe.IMAGE_SUBSYSTEM_NATIVE: "native", pe.IMAGE_SUBSYSTEM_WINDOWS_GUI: "Windows",
	pe.IMAGE_SUBSYSTEM_WINDOWS_CUI:     "Windows console",
	pe.IMAGE_SUBSYSTEM_EFI_APPLICATION: "UEFI application", pe.IMAGE_SUBSYSTEM_EFI_BOOT_SERVICE_DRIVER: "UEFI driver",
	pe.IMAGE_SUBSYSTEM_EFI_RUNTIME_DRIVER: "UEFI runtime driver", pe.IMAGE_SUBSYSTEM_EFI_ROM: "UEFI ROM",
}

// Subsystem returns what a file runs on.
func Subsystem(n uint16) string {
	if name := subsystems[n]; name != "" {
		return name
	}
	return fmt.Sprintf("subsystem %d", n)
}
