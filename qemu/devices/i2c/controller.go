// SPDX-License-Identifier: BSD-3-Clause

package i2c

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/sineferro/libhootl/clock"
)

var (
	// ErrSlow means that a step was not answered in time.
	ErrSlow = errors.New("i2c: a step that was not answered in time")
	// ErrLost means that the connection to QEMU has ended.
	ErrLost = errors.New("i2c: the connection to the bus was lost")
)

// Controller reads and writes the parts on a bus. Dial is required. Send writes to a part. For a transfer that reads, call the
// steps: begin with Start and end with Stop. In between, nobody else can use the bus.
//
// Start and Write return false if the part refuses. The transfer has not ended then, so call Stop. If a step returns an error,
// the transfer has ended, the connection is closed, and the bus is free. The next Start connects again. Until then, every other
// step fails with ErrLost.
//
// Do not use a Controller from several goroutines at once. To end a step from elsewhere, end its context.
type Controller struct {
	// Dial connects to the socket of a QEMU device i2c-extern-controller. Start calls it if there is no connection, and returns
	// its error as it is. A Dial that has to wait before it connects again may do so.
	Dial    func(context.Context) (net.Conn, error)
	Clock   clock.Clock   // measures the timeout; nil means the real clock
	Timeout time.Duration // for each step, without Dial; zero means 2 seconds

	conn net.Conn // nil if there is none
}

// Send writes bytes to the part at a 7-bit address, in a transfer of its own. It returns how many of them the part took. If they
// are fewer than all, and err is nil, the part refused the next one, or its address.
func (c *Controller) Send(ctx context.Context, address byte, b []byte) (taken int, err error) {
	ok, err := c.Start(ctx, address, false)
	for ok && taken < len(b) {
		if ok, err = c.Write(ctx, b[taken]); ok {
			taken++
		}
	}
	if err == nil {
		err = c.Stop(ctx)
	}
	return taken, err
}

// Start begins a transfer with the part at a 7-bit address, to read from it or to write to it. During a transfer it is a
// repeated start: it changes the direction without letting go of the bus.
func (c *Controller) Start(ctx context.Context, address byte, toRead bool) (bool, error) {
	if c.conn == nil {
		conn, err := c.Dial(ctx)
		if err != nil {
			return false, err
		}
		c.conn = conn
	}
	if toRead {
		return c.taken(ctx, startRead, address)
	}
	return c.taken(ctx, startWrite, address)
}

// Write writes one byte.
func (c *Controller) Write(ctx context.Context, b byte) (bool, error) { return c.taken(ctx, write, b) }

// Read reads one byte.
func (c *Controller) Read(ctx context.Context) (byte, error) { return c.step(ctx, read, 0) }

// Refuse tells the part that no more bytes will be read. Call it after the last Read.
func (c *Controller) Refuse(ctx context.Context) error {
	_, err := c.step(ctx, nak, 0)
	return err
}

// Stop ends the transfer.
func (c *Controller) Stop(ctx context.Context) error {
	_, err := c.step(ctx, stop, 0)
	return err
}

// Close closes the connection, if there is one, so that others can use the bus. The next Start connects again.
func (c *Controller) Close() {
	if c.conn != nil {
		c.conn.Close()
		c.conn = nil
	}
}

func (c *Controller) taken(ctx context.Context, op, v byte) (bool, error) {
	b, err := c.step(ctx, op, v)
	return err == nil && b == ack, err
}

func (c *Controller) step(ctx context.Context, op, v byte) (byte, error) {
	if c.Clock == nil {
		c.Clock = clock.Real()
	}
	conn := c.conn
	if conn == nil {
		return 0, ErrLost
	}
	// The time starts before the byte is sent, so that a test which has received the byte can advance the clock.
	step, cancel := clock.WithTimeout(ctx, c.Clock, cmp.Or(c.Timeout, 2*time.Second))
	defer cancel()
	inTime := context.AfterFunc(step, func() { conn.Close() })
	var b [1]byte
	_, err := conn.Write([]byte{op, v})
	if err == nil && op != nak && op != stop {
		_, err = io.ReadFull(conn, b[:])
	}
	switch {
	case !inTime():
		c.Close()
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, ErrSlow
	case err != nil:
		c.Close()
		return 0, ErrLost
	}
	return b[0], nil
}
