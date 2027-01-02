// SPDX-License-Identifier: BSD-3-Clause

// Package e2e tests snmp against the programs of net-snmp, which share no code with it. A test serves an agent made with snmp
// on a UDP port of this computer, and has snmpget, snmpwalk, snmpbulkwalk and snmpset talk to it.
//
// LIBHOOTL_SNMP names the directory of these programs. By default they are those in the PATH. Without one of them the tests are
// skipped, or fail if LIBHOOTL_E2E is "required".
package e2e
