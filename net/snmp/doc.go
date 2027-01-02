// SPDX-License-Identifier: BSD-3-Clause

// Package snmp is an SNMP agent of versions 2c and 3 (RFC 3412, 3414, 3416, 3417). Use it to have a simulated device answer
// the programs that manage devices.
//
// The agent knows nothing of what it shows. Each request asks Config.View for a View of one instant: Get and Next give values,
// and Check takes a SET, which is done in two steps and all or nothing. An OID names an instance, and a Value is one of the
// types that SNMP carries.
//
// Answer takes a datagram and returns the one that answers it, and Serve does that on a net.PacketConn. Get, GetNext, GetBulk
// and Set are served. Version 1, traps and informs are not.
//
// A client of version 2c gives a community. One of version 3 is a User of Config.Users, which proves itself with HMAC-SHA-1,
// SHA-256 or SHA-512 and may encrypt with AES-128, and is answered at that level only. The agent is one Engine: it answers a
// client that does not know it with a report, from which the client takes its ID, boots and time, and it refuses a signed
// message that is more than 150 seconds from its time. Within these, a message that comes twice is served twice. The one
// context is the default one, with the empty name.
//
// This security is there so that tools can log in to a simulator as they do to a device. It is not a guard of anything real:
// it keeps no account of wrong passwords, and the passwords are held in Config as plain text.
//
// What is no request, is longer than 8192 bytes or has an unknown community gets no answer. An answer over Config.MaxAnswer,
// or over what a client of version 3 says that it accepts, is a bulk answer that stops at the last binding that fits, and for
// other requests, it is tooBig.
package snmp
