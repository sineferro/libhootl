// SPDX-License-Identifier: BSD-3-Clause

package spi

import (
	"errors"
	"io"
)

// ErrFrame means that QEMU sent a request that the protocol does not have, or not at that point.
var ErrFrame = errors.New("spi: a request outside the protocol")

// Device is a part on a bus. Its methods must return at once, because QEMU stops the whole machine until they do.
//
// Serve calls all methods from its own goroutine, one at a time. A Device needs a lock only for what others change or read.
type Device interface {
	// Select begins a transaction. The last one may have had no end, if the connection was lost within it.
	Select()
	// Exchange receives a byte, and returns the one that the part sends at the same time. A real part has sent that before it
	// knows in, so it follows only from what came before.
	Exchange(in byte) (out byte)
	// Deselect ends the transaction.
	Deselect()
}

// The requests, as the package comment lists them.
const (
	begin    = 's'
	transfer = 't'
	end      = 'd'
)

// Serve makes d the part behind conn, a connection to the socket of a QEMU device ssi-extern, and closes conn at the end. It
// returns when the connection ends: nil if it ended between two requests, and an error otherwise. To end Serve, close conn.
func Serve(conn io.ReadWriteCloser, d Device) error {
	defer conn.Close()
	var req [2]byte
	selected := false
	for {
		if _, err := io.ReadFull(conn, req[:]); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		step, value := req[0], req[1]
		switch {
		case step == begin && !selected && value == 0:
			selected = true
			d.Select()
		case step == transfer && selected:
			if _, err := conn.Write([]byte{d.Exchange(value)}); err != nil {
				return err
			}
		case step == end && selected && value == 0:
			selected = false
			d.Deselect()
		default:
			return ErrFrame
		}
	}
}
