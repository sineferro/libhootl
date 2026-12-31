// SPDX-License-Identifier: BSD-3-Clause

package ipmi

// Privilege is a privilege level: what a user or a session may have at most, and what a command needs at least. Zero is no
// level.
type Privilege uint8

// The privilege levels, the lowest first.
const (
	PrivilegeCallback      Privilege = 0x01
	PrivilegeUser          Privilege = 0x02
	PrivilegeOperator      Privilege = 0x03
	PrivilegeAdministrator Privilege = 0x04
	PrivilegeOEM           Privilege = 0x05
)
