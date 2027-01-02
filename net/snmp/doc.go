// SPDX-License-Identifier: BSD-3-Clause

// Package snmp is an SNMP agent of version 2c (RFC 3416, RFC 3417). Use it to have a simulated device answer the programs that
// manage devices.
//
// The agent knows nothing of what it shows. Each request asks Config.View for a View of one instant: Get and Next give values,
// and Check takes a SET, which is done in two steps and all or nothing. An OID names an instance, and a Value is one of the
// types that SNMP carries.
//
// Answer takes a datagram and returns the one that answers it, and Serve does that on a net.PacketConn. Get, GetNext, GetBulk
// and Set are served. Version 1 and 3, traps and informs are not.
//
// What is no request, is longer than 8192 bytes or has an unknown community gets no answer. An answer over Config.MaxAnswer
// is a bulk answer that stops at the last binding that fits, and for other requests tooBig.
package snmp
