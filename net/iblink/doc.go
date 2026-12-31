// SPDX-License-Identifier: BSD-3-Clause

// Package iblink reads and writes what goes over the cable between an InfiniBand port in software and its switch, where that
// cable is UDP: whole packets of InfiniBand, and the commands of the link. Use it to write a card, a switch or a test of
// either. It opens no socket and keeps no state, and knows neither a card nor a switch.
//
// The format is that of pib, a driver by Minoru NAKAMURA (github.com/nminoru/pib), with two commands more, for credits.
//
// # Datagrams
//
// Each packet is one datagram. All numbers are big-endian.
//
//	8 bytes   the local header (LRH)
//	40 bytes  the global header (GRH), only where the local one says so
//	12 bytes  the base transport header (BTH). After it the headers of its opcode, the payload, and padding to 4 bytes
//	4 bytes   the place of the invariant CRC. It is written as 0, and nobody looks at it
//	8 bytes   the GUID of the port that sent it, in the place of the variant CRC
//
// The headers are those of the InfiniBand specification, but the fields of the local one are in another order:
//
//	2 bytes  the LID that it is for
//	1 byte   the virtual lane in the high 4 bits, and the version of this format in the low 4
//	1 byte   the service level in the high 4 bits, 2 reserved, and what follows in the low 2:
//	         0 a command, 2 the base transport header, 3 the global header and then the base one
//	2 bytes  the LID that it is from
//	2 bytes  5 reserved bits, and the length in words of 4 bytes, from this header to the invariant CRC
//
// So a datagram has 4 times that length and 8 bytes. A reader drops one of another size, and one of another version, whatever
// else is in it. In the global header the payload's length and the next header may be 0.
//
// # Commands
//
// A command follows the local header at once, whose LIDs are both Permissive. It is a number of 4 bytes, and has no transport
// header and no CRC. Waits and Credit have a total of 8 bytes behind the number, so that their datagrams have 28 bytes and
// the others 20.
//
//	1 Connect        from the card: let me in
//	2 ConnectAck     from the switch: the link is up
//	3 Disconnect     from the card: I go
//	4 DisconnectAck  from the switch: the link is down
//	5 Shutdown       from the switch: the same, unasked
//	6 Waits          from the card: I keep to credits, and have sent so many bytes in all
//	7 Credit         from the switch: you may have sent so many bytes in all, or NoLimit
//
// A packet for a queue pair above 1 counts as many bytes as the length in its local header says. Management, which is for the
// pairs 0 and 1, counts nothing, and commands do not either.
//
// The file testdata/datagrams.txt has examples of all this, and of what a reader has to drop, for a test in any language.
package iblink
