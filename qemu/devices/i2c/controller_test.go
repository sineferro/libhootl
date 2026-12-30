// SPDX-License-Identifier: BSD-3-Clause

package i2c_test

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock/clocktest"
	"github.com/sineferro/libhootl/qemu/devices/i2c"
)

func to(conn net.Conn) func(context.Context) (net.Conn, error) {
	return func(context.Context) (net.Conn, error) { return conn, nil }
}

// The two ends of the package meet: a controller writes and reads an EEPROM.
func TestController(t *testing.T) {
	part, _ := i2c.NewEEPROM(256)
	part.Set([]byte{1, 2, 3})
	served, dials := make(chan error, 1), 0
	c, ctx := &i2c.Controller{Dial: func(context.Context) (net.Conn, error) {
		dials++
		near, far := net.Pipe()
		go func() { served <- i2c.Serve(far, part) }()
		return near, nil
	}}, t.Context()
	defer c.Close()
	took := func(ok bool, err error) {
		t.Helper()
		if !ok || err != nil {
			t.Fatalf("a step gives %v, %v", ok, err)
		}
	}
	took(c.Start(ctx, 0x50, false))
	took(c.Write(ctx, 1))
	took(c.Write(ctx, 0xaa))
	took(true, c.Stop(ctx))
	took(c.Start(ctx, 0x50, false))
	took(c.Write(ctx, 0))
	took(c.Start(ctx, 0x50, true))
	for _, want := range []byte{1, 0xaa, 3} {
		if b, err := c.Read(ctx); b != want || err != nil {
			t.Errorf("it reads %#x, %v, want %#x", b, err, want)
		}
	}
	took(true, c.Refuse(ctx))
	took(true, c.Stop(ctx))
	part.SetSilent(true)
	if ok, err := c.Start(ctx, 0x50, true); ok || err != nil {
		t.Errorf("a part that is not there gives %v, %v, want a refusal", ok, err)
	}
	took(true, c.Stop(ctx))
	c.Close()
	c.Close()
	if err := <-served; err != nil {
		t.Errorf("Serve = %v at the end of the connection", err)
	}
	// Only a new transfer connects again, so that the rest of an old one never reaches a part.
	if _, err := c.Read(ctx); !errors.Is(err, i2c.ErrLost) || dials != 1 {
		t.Errorf("a step after the end gives %v after %d dials", err, dials)
	}
	part.SetSilent(false)
	if took(c.Start(ctx, 0x50, true)); dials != 2 {
		t.Errorf("%d dials for the next transfer", dials)
	}
}

// choosy is a part that takes some bytes of each transfer, and notes its steps.
type choosy struct {
	takes int
	steps string
}

func (p *choosy) Start(bool) bool { p.steps += "W"; return p.takes >= 0 }
func (p *choosy) Write(byte) bool { p.steps += "w"; p.takes--; return p.takes >= 0 }
func (p *choosy) Read() byte      { return 0 }
func (p *choosy) Stop()           { p.steps += "p" }

func TestControllerSends(t *testing.T) {
	for _, c := range []struct {
		name  string
		takes int
		want  int
		steps string
	}{
		{"every byte is taken", 3, 3, "Wwwwp"},
		{"one is refused", 1, 1, "Wwwp"},
		{"the address is refused", -1, 0, "Wp"},
	} {
		t.Run(c.name, func(t *testing.T) {
			part, served := &choosy{takes: c.takes}, make(chan struct{})
			bus := &i2c.Controller{Dial: func(context.Context) (net.Conn, error) {
				near, far := net.Pipe()
				go func() { defer close(served); _ = i2c.Serve(far, part) }()
				return near, nil
			}}
			n, err := bus.Send(t.Context(), 0x50, []byte{1, 2, 3})
			bus.Close()
			<-served
			if n != c.want || err != nil || part.steps != c.steps {
				t.Errorf("Send = %d, %v by the steps %s, want %d by %s", n, err, part.steps, c.want, c.steps)
			}
		})
	}
	t.Run("the bus ends midway", func(t *testing.T) {
		bus := &i2c.Controller{Dial: func(context.Context) (net.Conn, error) {
			near, far := net.Pipe()
			go func() {
				defer far.Close()
				for range 2 { // the address and a byte
					_, _ = io.ReadFull(far, make([]byte, 2))
					_, _ = far.Write([]byte{0})
				}
			}()
			return near, nil
		}}
		if n, err := bus.Send(t.Context(), 0x50, []byte{1, 2, 3}); n != 1 || !errors.Is(err, i2c.ErrLost) {
			t.Errorf("Send = %d, %v, want 1 and ErrLost", n, err)
		}
	})
	t.Run("no bus", func(t *testing.T) {
		gone := errors.New("gone")
		bus := &i2c.Controller{Dial: func(context.Context) (net.Conn, error) { return nil, gone }}
		if n, err := bus.Send(t.Context(), 0x50, []byte{1}); n != 0 || err != gone { //nolint:errorlint // as it is
			t.Errorf("Send = %d, %v", n, err)
		}
	})
}

// A step that is never answered ends by its timeout or its context, and frees the bus.
func TestControllerUnanswered(t *testing.T) {
	for _, c := range []struct {
		name string
		end  func(clk *clocktest.Spy, cancel func())
		want error
	}{
		{"late", func(clk *clocktest.Spy, _ func()) {
			if clk.Armed(3*time.Second) != 1 {
				t.Error("the step does not wait as long as its controller says")
			}
			clk.Advance(3 * time.Second)
		}, i2c.ErrSlow},
		{"cancelled", func(_ *clocktest.Spy, cancel func()) { cancel() }, context.Canceled},
	} {
		t.Run(c.name, func(t *testing.T) {
			near, far := net.Pipe()
			defer far.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			clk := clocktest.NewSpy(time.Unix(0, 0))
			out := make(chan error, 1)
			go func() {
				_, err := (&i2c.Controller{Dial: to(near), Clock: clk, Timeout: 3 * time.Second}).Start(ctx, 0x50, true)
				out <- err
			}()
			if _, err := io.ReadFull(far, make([]byte, 2)); err != nil {
				t.Fatal(err)
			}
			c.end(clk, cancel)
			if err := <-out; !errors.Is(err, c.want) {
				t.Errorf("Start = %v, want %v", err, c.want)
			}
			if _, err := far.Read(make([]byte, 1)); err != io.EOF {
				t.Errorf("the bus is not free: %v", err)
			}
		})
	}
}

// closing is a bus that has gone, and says whether it was closed at this end too.
type closing struct {
	net.Conn
	closed bool
}

func (*closing) Write(b []byte) (int, error) { return len(b), nil }
func (*closing) Read([]byte) (int, error)    { return 0, io.EOF }
func (c *closing) Close() error              { c.closed = true; return nil }

func TestControllerLosesTheBus(t *testing.T) {
	conn := new(closing)
	if _, err := (&i2c.Controller{Dial: to(conn)}).Start(t.Context(), 0x50, true); !errors.Is(err, i2c.ErrLost) || !conn.closed {
		t.Errorf("Start = %v, and the connection is closed: %v", err, conn.closed)
	}
}
