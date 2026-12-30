// SPDX-License-Identifier: BSD-3-Clause

package rmcp

// Privilege is a privilege level. In an Open Session Request, zero asks for the highest level that the proposed algorithms
// allow.
type Privilege uint8

// The privilege levels.
const (
	PrivilegeCallback      Privilege = 0x01
	PrivilegeUser          Privilege = 0x02
	PrivilegeOperator      Privilege = 0x03
	PrivilegeAdministrator Privilege = 0x04
	PrivilegeOEM           Privilege = 0x05
)
