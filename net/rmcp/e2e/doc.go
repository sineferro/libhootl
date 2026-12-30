// SPDX-License-Identifier: BSD-3-Clause

// Package e2e tests rmcp against ipmitool, which shares no code with it. A test starts a management controller made with rmcp on
// a UDP port of this computer, and has ipmitool talk to it.
//
// LIBHOOTL_IPMITOOL names the ipmitool program. By default it is the one in the PATH. Without the program the tests are skipped,
// or fail if LIBHOOTL_E2E is "required".
package e2e
