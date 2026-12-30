// SPDX-License-Identifier: BSD-3-Clause

// Package e2e tests the packages below qemu, and pcie/vfiouser, against a real QEMU. No firmware runs in it: the processor never
// starts. The tests read and write the machine's registers through QEMU's qtest protocol, in place of the firmware.
//
// LIBHOOTL_QEMU names the directory with the programs of github.com/sineferro/qemu-build. Without it the tests are skipped, or
// fail if LIBHOOTL_E2E is "required".
package e2e
