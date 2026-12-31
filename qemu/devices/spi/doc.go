// SPDX-License-Identifier: BSD-3-Clause

// Package spi simulates parts on the SPI buses of a management controller that a QEMU emulates, so that the controller's
// firmware finds the parts of a real board there, such as a CPLD.
//
// To add a part with registers, describe it to NewRegisters. For any other part, write your own Device. Then connect to the
// socket of QEMU's device for it, and call Serve. QEMU has flash chips itself.
//
// QEMU itself does not have the device that this needs, ssi-extern, one for each part. It is in the builds of
// github.com/sineferro/qemu-build from 11.2.0-sineferro-6 on. QEMU stops the whole machine while it waits for a
// part's answer, its monitor too. So every part answers at once from what it holds, and never waits for the monitor.
//
// QEMU listens on a unix socket for each device. A request is two bytes, a step and a value, which is 0 where it says nothing:
//
//	s  the part is selected         no answer
//	t  the controller sends a byte  the byte that the part sends at the same time
//	d  the part is selected no more no answer
//
// Both ends send at the same time, bit by bit. So the answer to a byte cannot depend on that byte: what a command asks for begins
// with the next byte at the earliest.
//
// Serve alone writes to the connection, one byte for each t and nothing else. QEMU could take a stray byte for the next answer,
// so nobody else may write there.
//
// QEMU ends the connection if an answer takes longer than its property timeout-ms, a second by default, or if nobody reads its
// requests for as long. Connect again then. QEMU sees a new connection when the controller next selects the part, and until then
// it says nothing, even if the part is selected now. While a part is selected and nobody plays it, the firmware reads the
// property idle-value, which is 0 by default. On a board that pulls the line up it is 0xff.
package spi
