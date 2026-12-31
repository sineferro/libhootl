// SPDX-License-Identifier: BSD-3-Clause

package pldm

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/qemu/devices/i2c"
)

// redialAfter is how long the wire waits before it connects again where it let a connection go.
const redialAfter = 100 * time.Millisecond

var (
	errRefused = errors.New("a frame the controller refused")
	errSlow    = errors.New("a frame the controller did not answer in time")
	errLost    = errors.New("the connection to the bus was lost")
)

// wire writes frames to the controller as another master of its bus. It is for one goroutine, and keeps its connection between
// frames.
type wire struct {
	clock clock.Clock
	dial  func(context.Context) (net.Conn, error)
	to    uint8

	bus   *i2c.Controller
	pause time.Duration // owed before the next dial
}

// send writes one frame. A frame that is not taken is dropped: what is above sends again.
func (w *wire) send(ctx context.Context, frame []byte) error {
	if w.bus == nil {
		w.bus = &i2c.Controller{Dial: w.redial, Clock: w.clock}
	}
	n, err := w.bus.Send(ctx, w.to, frame)
	switch {
	case err != nil:
		w.pause = redialAfter
		if errors.Is(err, i2c.ErrSlow) {
			return errSlow
		}
		return errLost
	case n < len(frame):
		return errRefused
	}
	return nil
}

func (w *wire) redial(ctx context.Context) (net.Conn, error) {
	if w.pause > 0 {
		if err := clock.Wait(ctx, w.clock, w.pause); err != nil {
			return nil, err
		}
		w.pause = 0
	}
	return w.dial(ctx)
}

// close lets the connection go, which frees the bus.
func (w *wire) close() {
	if w.bus != nil {
		w.bus.Close()
	}
}
