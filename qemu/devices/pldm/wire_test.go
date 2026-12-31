// SPDX-License-Identifier: BSD-3-Clause

package pldm

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/mctp"
	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/message"
	"github.com/sineferro/libhootl/testing/await"
)

// bus is the emulator's controller socket: it answers each request of the protocol by what answer says, and records it.
type bus struct {
	got    chan [2]byte
	answer func(req [2]byte) (byte, bool) // false: none
	dials  int
	closed chan struct{}
}

func newBus() *bus {
	return &bus{got: make(chan [2]byte, 1024), closed: make(chan struct{}, 16),
		answer: func([2]byte) (byte, bool) { return 0, true }}
}

func (b *bus) dial(context.Context) (net.Conn, error) {
	b.dials++
	ours, theirs := net.Pipe()
	answer := b.answer
	go func() {
		defer func() { b.closed <- struct{}{} }()
		var req [2]byte
		for {
			if _, err := io.ReadFull(theirs, req[:]); err != nil {
				return
			}
			b.got <- req
			if req[0] == 'p' {
				continue
			}
			if v, ok := answer(req); ok {
				if _, err := theirs.Write([]byte{v}); err != nil {
					return
				}
			}
		}
	}()
	return ours, nil
}

// sent is the requests up to and with the next stop.
func (b *bus) sent(t *testing.T) (out [][2]byte) {
	t.Helper()
	for {
		if out = append(out, await.Within(t, b.got, "the stop")); out[len(out)-1][0] == 'p' {
			return out
		}
	}
}

func TestWire(t *testing.T) {
	frame := []byte{0x0f, 5, 0x3b, 1, 0, 9, 0xc8, 0x77}
	ctx := t.Context()
	t.Run("a frame is written to the controller's address, byte by byte", func(t *testing.T) {
		b := newBus()
		w := &wire{clock: clock.NewDriven(time.Unix(0, 0)), dial: b.dial, to: bmcAddr}
		for range 2 {
			if err := w.send(ctx, frame); err != nil {
				t.Fatal(err)
			}
			got := b.sent(t)
			want := [][2]byte{{'W', bmcAddr}}
			for _, c := range frame {
				want = append(want, [2]byte{'w', c})
			}
			want = append(want, [2]byte{'p', 0})
			if len(got) != len(want) || !bytes.Equal(flat(got), flat(want)) {
				t.Errorf("sent %v", got)
			}
		}
		if b.dials != 1 {
			t.Errorf("%d dials", b.dials)
		}
	})
	t.Run("a refused start drops the frame and keeps the connection", func(t *testing.T) {
		b := newBus()
		b.answer = func(r [2]byte) (byte, bool) { return 1, true }
		w := &wire{clock: clock.NewDriven(time.Unix(0, 0)), dial: b.dial, to: bmcAddr}
		if err := w.send(ctx, frame); err != errRefused {
			t.Fatalf("send = %v", err)
		}
		if got := b.sent(t); len(got) != 2 {
			t.Errorf("sent %v", got)
		}
	})
	t.Run("an answer past 2 s drops the frame, disconnects, and dials again 100 ms later", func(t *testing.T) {
		b := newBus()
		b.answer = func([2]byte) (byte, bool) { return 0, false }
		clk := clock.NewDriven(time.Unix(0, 0))
		w := &wire{clock: clk, dial: b.dial, to: bmcAddr}
		done := make(chan error, 1)
		go func() { done <- w.send(ctx, frame) }()
		<-b.got
		clk.Advance(2*time.Second - time.Nanosecond)
		select {
		case err := <-done:
			t.Fatalf("ended early: %v", err)
		default:
		}
		clk.Advance(time.Nanosecond)
		if err := <-done; err != errSlow {
			t.Fatalf("send = %v", err)
		}
		<-b.closed
		b.answer = func([2]byte) (byte, bool) { return 0, true }
		go func() { done <- w.send(ctx, frame) }()
		if err := clk.BlockUntil(1, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		if b.dials != 1 {
			t.Fatal("dialled before the pause")
		}
		clk.Advance(100 * time.Millisecond)
		if err := <-done; err != nil || b.dials != 2 {
			t.Fatalf("send = %v after %d dials", err, b.dials)
		}
	})
	t.Run("a full queue refuses the next frame's first byte", func(t *testing.T) {
		u := newUpdater(t)
		f := getEID(t)
		for i := range 8 {
			if !u.write(f) {
				t.Fatalf("frame %d refused", i)
			}
		}
		if !u.d.Start(false) {
			t.Fatal("the address was refused")
		}
		if u.d.Write(f[0]) {
			t.Error("the first byte of a ninth frame was taken")
		}
		u.d.Stop()
		u.pump()
		if n := len(u.got()); n != 8 {
			t.Errorf("%d answers", n)
		}
		u.dropped(errQueue, 1)
	})
	t.Run("the target answers while the device waits on the controller", func(t *testing.T) {
		u := newUpdater(t)
		release := make(chan struct{})
		waiting := make(chan struct{})
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			u.d.cfg.Clock = clock.NewDriven(u.now)
			u.d.run(ctx, func(context.Context, []byte) error {
				waiting <- struct{}{}
				<-release
				return nil
			})
		}()
		u.write(getEID(t))
		<-waiting
		if !u.write(getEID(t)) {
			t.Error("the target waited for the send")
		}
		close(release)
		<-waiting
		cancel()
		<-done
	})
	t.Run("run sends an unanswered request again when its time comes", func(t *testing.T) {
		u := newUpdater(t)
		clk := clock.NewDriven(u.now)
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		sends := make(chan []byte, 16)
		u.to(2, 0)
		go func() {
			defer close(done)
			u.d.cfg.Clock = clk
			u.d.run(ctx, func(_ context.Context, f []byte) error {
				sends <- bytes.Clone(f)
				return nil
			})
		}()
		defer func() { cancel(); <-done }()
		next := func() []byte {
			t.Helper()
			return await.Within(t, sends, "what is sent")
		}
		u.inst++
		u.deliverQueued(u.msg(mctp.TypePLDM, request(u.inst, message.TypeUpdate, message.CmdUpdateComponent,
			updateComponent(1, 100, str("2.0")))))
		next() // the answer
		asked := next()
		if err := clk.BlockUntil(1, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		clk.Advance(2 * time.Second)
		if got := next(); !bytes.Equal(got, asked) {
			t.Errorf("sent %x, want the request again %x", got, asked)
		}
	})
	t.Run("ApplyComplete goes when the part tells that the image landed", func(t *testing.T) {
		u := newUpdater(t)
		u.to(5, 100)
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		sends := make(chan []byte, 16)
		go func() {
			defer close(done)
			u.d.cfg.Clock = clock.NewDriven(u.now)
			u.d.run(ctx, func(_ context.Context, f []byte) error {
				sends <- bytes.Clone(f)
				return nil
			})
		}()
		defer func() { cancel(); <-done }()
		u.part.set(State{Active: "1.0", Pending: "2.0"})
		u.d.Changed()
		select {
		case b := <-sends:
			f, err := mctp.DecodeFrame(bmcAddr, b)
			if err != nil {
				t.Fatal(err)
			}
			m, _, err := u.re.Add(f, u.now)
			if err != nil {
				t.Fatal(err)
			}
			if s := u.one(u.sort([]mctp.Message{m}), message.CmdApplyComplete); !bytes.Equal(s.data, []byte{0, 0, 0}) {
				t.Errorf("%x", s.data)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("nothing was sent")
		}
	})
	t.Run("a send that fails is counted", func(t *testing.T) {
		u := newUpdater(t)
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		tried := make(chan struct{})
		go func() {
			defer close(done)
			u.d.cfg.Clock = clock.NewDriven(u.now)
			u.d.run(ctx, func(context.Context, []byte) error {
				tried <- struct{}{}
				return errSlow
			})
		}()
		// A send is counted once it has returned, which the next send shows.
		for range 3 {
			u.write(getEID(t))
			<-tried
		}
		cancel()
		<-done
		if n := u.d.dropped(errSlow); n < 2 {
			t.Errorf("%d failures counted", n)
		}
	})
}

func flat(r [][2]byte) []byte {
	var out []byte
	for _, x := range r {
		out = append(out, x[0], x[1])
	}
	return out
}

// An agent that has no data yet is asked again after a second, though nothing else wakes the device then.
func TestRunAsksLaterForData(t *testing.T) {
	u := newUpdater(t)
	if r := u.respond(u.to(3, 100), message.RetryData, nil); r.then != nil {
		t.Fatalf("asked at once: %+v", r.then)
	}
	clk := clock.NewDriven(u.now)
	u.d.cfg.Clock = clk
	ctx, cancel := context.WithCancel(t.Context())
	done, sends := make(chan struct{}), make(chan []byte, 16)
	send := func(_ context.Context, f []byte) error { sends <- bytes.Clone(f); return nil }
	go func() { defer close(done); u.d.run(ctx, send) }()
	defer func() { cancel(); <-done }()
	if err := clk.BlockUntil(1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	clk.Advance(retryAfter)
	f, err := mctp.DecodeFrame(bmcAddr, await.Within(t, sends, "the request for data"))
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := u.re.Add(f, u.now)
	if err != nil {
		t.Fatal(err)
	}
	u.one(u.sort([]mctp.Message{m}), message.CmdRequestFirmwareData)
}
