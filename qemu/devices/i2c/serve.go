// SPDX-License-Identifier: BSD-3-Clause

package i2c

import (
	"errors"
	"io"
)

// ErrFrame means that QEMU sent a request that the protocol does not have.
var ErrFrame = errors.New("i2c: a request outside the protocol")

// Device is a part on a bus. Its methods must return at once, because QEMU stops the whole machine until they do.
//
// Serve calls all methods from its own goroutine, one at a time. A Device needs a lock only for what others change or read.
type Device interface {
	// Start begins a transfer, or changes its direction. It returns false if the part does not answer.
	Start(read bool) bool
	// Write receives a byte. It returns false if the part refuses the byte.
	Write(b byte) bool
	// Read returns the next byte.
	Read() byte
}

// Stopper is a Device that needs to know when a transfer has ended.
type Stopper interface{ Stop() }

// Repeater is a Device that needs to know of a repeated start. Repeat is called before the Start that begins the next part of the
// transfer.
type Repeater interface{ Repeat() }

// The requests, as the package comment lists them, and their answers.
const (
	startWrite = 'W'
	startRead  = 'R'
	write      = 'w'
	read       = 'r'
	nak        = 'n'
	stop       = 'p'

	ack    = 0
	refuse = 1
	// idle is the byte that a bus reads as when no part answers.
	idle = 0xff
)

// Serve makes d the part behind conn, a connection to the socket of a QEMU device i2c-extern, and closes conn at the end. It
// returns when the connection ends: nil if it ended between two requests, and an error otherwise. To end Serve, close conn.
func Serve(conn io.ReadWriteCloser, d Device) error {
	defer conn.Close()
	var req [2]byte
	open := false
	for {
		if _, err := io.ReadFull(conn, req[:]); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		var answer byte
		switch req[0] {
		case startWrite, startRead:
			if r, ok := d.(Repeater); ok && open {
				r.Repeat()
			}
			open = d.Start(req[0] == startRead)
			answer = status(open)
		case write:
			answer = status(open && d.Write(req[1]))
		case read:
			answer = idle
			if open {
				answer = d.Read()
			}
		case nak:
			continue
		case stop:
			if s, ok := d.(Stopper); ok {
				s.Stop()
			}
			open = false
			continue
		default:
			return ErrFrame
		}
		if _, err := conn.Write([]byte{answer}); err != nil {
			return err
		}
	}
}

func status(ok bool) byte {
	if ok {
		return ack
	}
	return refuse
}
