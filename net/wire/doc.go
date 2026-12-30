// SPDX-License-Identifier: BSD-3-Clause

// Package wire reads and writes HTTP/1.1 messages exactly as they are: header order, case, duplicates and raw body bytes.
//
// Package net/http cannot do this. It changes the case of header names, loses their order and adds headers of its own. That is
// wrong for a proxy that records what was sent, and for a server that has to answer exactly like some device. With wire, a
// message that was read keeps each header line as it came. A message that is written has exactly the lines that the caller gave.
// If the caller changes the value of a header that was read, the new value is written: see Header.
// A caller that wants a Date or Content-Length header adds it.
//
// Every read is limited. A line may have 64 KiB. A head may have 1 MiB and 256 headers, and so may the trailers after a body. At
// most 8 interim (1xx) answers may come before the final one. The length that a peer announces never decides how much memory is
// allocated. A body is read through an io.Reader that ends where the body does.
//
// ReadRequest refuses a request with Transfer-Encoding and returns ErrTransferEncoding. If it got the end of such a body wrong,
// it would read the rest as the next request. An answer to HEAD and an answer with status 204 or 304 have no body, whatever their
// headers say.
//
// Status 101 is the last answer on a connection, as the peer speaks another protocol from there on. This package does not read
// what follows.
//
// When a message from the peer is refused, the error wraps ErrMalformed. When a message that the caller wants to send is refused,
// it wraps ErrInvalid. Both name the broken rule. Neither quotes the message, which may contain a password.
//
// The package does not speak HTTP/2. A Client sends one request at a time.
package wire
