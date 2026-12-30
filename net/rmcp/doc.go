// SPDX-License-Identifier: BSD-3-Clause

// Package rmcp reads and writes the packets of IPMI over LAN (IPMI 2.0, revision 1.1), and has the cryptography of its RMCP+
// sessions. Use it to write a management controller, called the managed system here, or a client, called the remote console. It
// does not open sockets and has no timeouts: those are up to the program.
//
// Decode reads a datagram and returns a Ping, a Pong, a Legacy or a Packet. Encode writes one that belongs to no session. The
// payload of a Packet is an IPMI Message, serial over LAN (SOL), or a step in opening a session.
//
// To open a session, both sides exchange OpenRequest, OpenResponse and RAKP1 to RAKP4, and fill in a Handshake from them. The
// Handshake computes and verifies the codes that prove who knows the password. At the end it returns a Cipher. From then on, Seal
// protects each packet that you send, and Open checks and decrypts each one that you receive. Keep one Window for each session.
// It makes Open refuse packets that come twice.
//
// Only IPMI 2.0 sessions are supported. IPMI 1.5 is supported outside a session, because clients use it to ask a system what it
// supports.
//
// Every input that breaks the format is refused, and so is one whose length does not match its content. The error wraps one of
// the errors of this package. It may name the rule, but never quotes the input, which may hold a secret. Reserved bits are
// ignored when read and written as 0. A Key and a Cipher never print their content.
//
// The package does not make random numbers. The caller provides them, along with initialization vectors and session ids.
package rmcp
