// SPDX-License-Identifier: BSD-3-Clause

// Package rmcptest is a remote console of IPMI over LAN, for testing a server that acts as a managed system. It opens RMCP+
// sessions, runs commands inside and outside them, and breaks the protocol where a test asks it to. Client.Login opens a
// session, and Session.Command runs a command in it.
//
// The console reads and writes datagrams with package rmcp. If the server does too, a mistake in rmcp can stay hidden, so
// test such a server with another client as well.
//
// # What is sent
//
// The console sends nothing that the test did not ask for. Login sends an Open Session Request and RAKP Messages 1 and 3. A
// real console first asks for the Capabilities and the CipherSuites, and then calls SetPrivilege, since a session starts at
// user level.
//
// A test can break the protocol in three ways:
//   - Call the steps of a Setup one by one. A test can leave a step out, repeat it, or change the Handshake between two steps.
//     It can also go on after a step that failed.
//   - Set Client.Outgoing. It gets each datagram before it is sent, and returns what to send in its place.
//   - Send any bytes with Client.Send, and read the answer with Client.Receive. Session.Seal makes a packet for Send, with the
//     ID and the Sequence that the test has set.
//
// All random numbers, initialization vectors, session ids and tags come from the seed given to New. The same calls with the
// same answers therefore send the same bytes.
//
// # What went wrong
//
// A refusal by the server is a StatusError in a session setup and a CompletionError from a command. The answer is returned
// with either. If no answer comes, the error is ErrSilent. If the port is closed, it is the error of the connection, such as
// syscall.ECONNREFUSED.
//
// # Waiting for silence
//
// To learn quickly that a server does not answer, set Client.Fence. Each call then sends a ping after its datagram and ends
// when the pong comes. If nothing came before the pong, the error is ErrSilent; if two answers came, it is ErrAnswer. This is
// right only for a server that answers in the order in which it receives, so Fence is off by default. If a command makes the
// server go down, no pong comes: set Client.Prompt too, and the call ends at the answer.
//
// Without Fence, or if no pong comes, a call waits for Client.Wait on the Client's clock. With a clock.Driven, run the call
// on another goroutine and advance the clock. An answer that is still on its way at that moment counts as silence. Do not
// share that clock with the server: BlockUntil would count the server's timers too, and advancing the clock would make the
// server's sessions older. The context of a call always ends it, whatever the clock does.
//
// # Serial over LAN
//
// Session.Activate starts serial over LAN. Its packets may arrive during any call; the Client keeps them for SOL.Next,
// SOL.Type and SOL.Read. Type and Read follow the protocol as a real console does, except that they never send a packet
// again. Send and Next handle single packets, right or wrong, as the test makes them.
package rmcptest
