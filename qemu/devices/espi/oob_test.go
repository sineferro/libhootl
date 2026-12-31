// SPDX-License-Identifier: BSD-3-Clause

package espi

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sineferro/libhootl/clock/clocktest"
	"github.com/sineferro/libhootl/qemu/devices/espi/espitest"
	"github.com/sineferro/libhootl/testing/await"
)

// note is a message for the firmware that says n.
func note(n byte) []byte { return []byte{0x0e, 0x30, 2, 0x03, n} }

// sends calls Send from another goroutine. It returns once the message is in its place behind those before it.
func sends(ctx context.Context, t *testing.T, h *Host, clk *clocktest.Spy, message []byte) (ended <-chan error) {
	t.Helper()
	n, out := clk.Armed(takeBound), make(chan error, 1)
	go func() { out <- h.Send(ctx, message) }()
	clk.AwaitArms(t, takeBound, n+1)
	return out
}

func ends(t *testing.T, what string, ended <-chan error, want error) {
	t.Helper()
	if err := await.Within(t, ended, "the end of "+what); !errors.Is(err, want) {
		t.Errorf("%s ended with %v, want %v", what, err, want)
	}
}

func TestSend(t *testing.T) {
	up := func(t *testing.T) (*wired, *espitest.Bus) {
		t.Helper()
		w, b := newWired(t), espitest.NewBus(7)
		w.join(b)
		w.settled(0)
		return w, b
	}
	t.Run("a message of any length that the bus allows arrives as it is", func(t *testing.T) {
		w, b := up(t)
		for i, n := range []int{3, 255, 256, 265} {
			message := bytes.Repeat([]byte{byte(n)}, n)
			if err := w.h.Send(t.Context(), message); err != nil {
				t.Fatal(err)
			}
			want := append([]byte{0x21, byte(n >> 8), byte(n)}, message...)
			if got := b.Answers(); len(got) != i+1 || !bytes.Equal(got[i], want) {
				t.Errorf("a message of %d bytes arrives as % x", n, got)
			}
		}
		for _, n := range []int{0, 2, 266} {
			if err := w.h.Send(t.Context(), make([]byte, n)); !errors.Is(err, ErrSize) {
				t.Errorf("a message of %d bytes: %v", n, err)
			}
		}
	})
	// The bus fails the test if a message comes before the last one was taken.
	t.Run("messages of many callers go one at a time, each once", func(t *testing.T) {
		w, b := up(t)
		const callers, each = 8, 20
		var gs sync.WaitGroup
		for c := range callers {
			gs.Go(func() {
				for i := range each {
					if err := w.h.Send(t.Context(), note(byte(c*each+i))); err != nil {
						t.Error(err)
					}
				}
			})
		}
		gs.Wait()
		got, last := map[byte]bool{}, [callers]int{}
		for _, m := range b.Answers() {
			n := int(m[len(m)-1])
			if got[byte(n)] || n%each < last[n/each] {
				t.Errorf("the message %d came twice, or late", n)
			}
			got[byte(n)], last[n/each] = true, n%each
		}
		if len(got) != callers*each {
			t.Errorf("%d messages arrived, want %d", len(got), callers*each)
		}
	})
	t.Run("a firmware without a buffer is waited for", func(t *testing.T) {
		w, b := up(t)
		b.Fill()
		first := sends(t.Context(), t, w.h, w.clk, note(1))
		b.Await(t, "the first message", b.Held)
		second := sends(t.Context(), t, w.h, w.clk, note(2))
		b.Drain()
		ends(t, "the first", first, nil)
		ends(t, "the second", second, nil)
		if got := b.Answers(); len(got) != 2 || got[0][7] != 1 || got[1][7] != 2 {
			t.Errorf("the firmware got % x", got)
		}
	})
	t.Run("a message waits for a connection, and survives the loss of one", func(t *testing.T) {
		w, b := newWired(t), espitest.NewBus(7)
		b.Fill()
		message := sends(t.Context(), t, w.h, w.clk, note(1))
		part, _ := w.join(b)
		b.Await(t, "the message", b.Held)
		part()
		b.Drain()
		w.join(b)
		ends(t, "the message", message, nil)
		if got := b.Answers(); len(got) != 1 {
			t.Errorf("the firmware got % x, want one message", got)
		}
	})
	t.Run("a firmware that restarts ends what is under way, and gets what comes after", func(t *testing.T) {
		w, b := up(t)
		b.Fill()
		first := sends(t.Context(), t, w.h, w.clk, note(1))
		b.Await(t, "the first message", b.Held)
		second := sends(t.Context(), t, w.h, w.clk, note(2))
		b.Restart()
		ends(t, "the first", first, ErrReset)
		ends(t, "the second", second, ErrReset)
		b.Drain()
		if err := w.h.Send(t.Context(), note(3)); err != nil {
			t.Fatal(err)
		}
		if got := b.Answers(); len(got) != 1 || got[0][7] != 3 {
			t.Errorf("the firmware got % x, want the third", got)
		}
	})
}

// newSender is a far end that a host sends to by a clock of the test's, connected to it.
func newSender(t *testing.T) (f *far, clk *clocktest.Spy, host uint64) {
	t.Helper()
	f, clk = newFar(40), clocktest.NewSpy(epoch)
	f.h.cfg.Clock = clk
	me, _, err := f.connect(t, 7, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f, clk, me.id
}

// notes has the number and the content of each note among what the host sent.
func notes(sent []frame) (out [][2]byte) {
	for _, m := range of(sent, typeOOB) {
		out = append(out, [2]byte{m[0], m[len(m)-1]})
	}
	return out
}

func gets(t *testing.T, what string, sent []frame, want ...[2]byte) {
	t.Helper()
	if got := notes(sent); !slices.Equal(got, want) {
		t.Errorf("%s: the emulator gets %v, want %v", what, got, want)
	}
}

// thrownAway is the emulator's word that it took a message and lost it to a reset.
func thrownAway(number uint32) frame {
	k := taken(oobChannel, number)
	k.body[1] = 1
	return k
}

func TestSendThatFails(t *testing.T) {
	t.Run("a message that is never taken is given up, and those after it still wait for it", func(t *testing.T) {
		f, clk, _ := newSender(t)
		first := sends(t.Context(), t, f.h, clk, note(1))
		gets(t, "at first", f.step(t), [2]byte{1, 1})
		clk.Advance(takeBound - 1)
		second := sends(t.Context(), t, f.h, clk, note(2))
		clk.Advance(1)
		ends(t, "the first", first, ErrSlow)
		gets(t, "after the first was given up", f.step(t))
		// The word on the first comes late, and is none on the second.
		if err := f.h.take(taken(oobChannel, 1)); err != nil {
			t.Fatal(err)
		}
		gets(t, "after the first was taken", f.step(t), [2]byte{2, 2})
		if err := f.h.take(thrownAway(2)); err != nil {
			t.Fatal(err)
		}
		ends(t, "the second", second, ErrReset)
	})
	t.Run("a caller that gives up takes back a message that has not gone out", func(t *testing.T) {
		f, clk, _ := newSender(t)
		sends(t.Context(), t, f.h, clk, note(1))
		f.step(t)
		ctx, cancel := context.WithCancel(t.Context())
		second := sends(ctx, t, f.h, clk, note(2))
		third := sends(t.Context(), t, f.h, clk, note(3))
		cancel()
		ends(t, "the second", second, context.Canceled)
		if err := f.h.take(taken(oobChannel, 1)); err != nil {
			t.Fatal(err)
		}
		gets(t, "next", f.step(t), [2]byte{2, 3})
		if err := f.h.take(taken(oobChannel, 2)); err != nil {
			t.Fatal(err)
		}
		ends(t, "the third", third, nil)
		waits := clk.Armed(takeBound)
		if err := f.h.Send(ctx, note(4)); !errors.Is(err, context.Canceled) || clk.Armed(takeBound) != waits {
			t.Errorf("a call whose context has ended before: %v", err)
		}
	})
	t.Run("the emulator's word on the flash is none on a message", func(t *testing.T) {
		f, clk, _ := newSender(t)
		f.h.cfg.Flash = &Flash{Chip: numbered(), Size: chipSize}
		message := sends(t.Context(), t, f.h, clk, note(1))
		if err := f.takes(flashFrame(1, flashAsk(0, 3, 1, 0))); err != nil {
			t.Fatal(err)
		}
		gets(t, "at first", f.step(t), [2]byte{1, 1})
		if err := errors.Join(f.h.take(taken(flashChannel, 1)), f.h.take(thrownAway(1))); err != nil {
			t.Fatal(err)
		}
		ends(t, "the message", message, ErrReset)
	})
}

// The next connection tells what became of a message that was on its way when the last one ended.
func TestSendOverConnections(t *testing.T) {
	for name, c := range map[string]struct {
		id          uint64 // of the emulator that comes
		took        uint32 // the messages that it says to have taken
		controllers uint32
		first       error
		second      error
		gets        [][2]byte
	}{
		"it was not taken":                {7, 0, 1, nil, nil, [][2]byte{{1, 1}, {2, 2}}},
		"it was taken":                    {7, 1, 1, nil, nil, [][2]byte{{2, 2}}},
		"the firmware restarted":          {7, 0, 2, ErrReset, ErrReset, nil},
		"it was taken before the restart": {7, 1, 2, ErrUnsure, ErrReset, nil}, // or after it, or thrown away
		"it is another emulator":          {8, 0, 1, ErrReset, ErrReset, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f, clk, me := newSender(t)
			first := sends(t.Context(), t, f.h, clk, note(1))
			f.step(t)
			second := sends(t.Context(), t, f.h, clk, note(2))
			f.h.end()
			_, sent, err := f.connectAt(t, c.id, me, c.took, c.controllers)
			got := notes(sent)
			for i := 0; i < len(got) && err == nil; i++ {
				err = f.h.take(taken(oobChannel, uint32(got[i][0])))
				got = append(got, notes(f.step(t))...)
			}
			if err != nil || !slices.Equal(got, c.gets) {
				t.Errorf("the emulator gets %v (%v), want %v", got, err, c.gets)
			}
			ends(t, "the first", first, c.first)
			ends(t, "the second", second, c.second)
		})
	}
}

// An emulator that this end came to as another cannot tell what became of the message that was on its way. It ran on, so what
// did not go out yet does.
func TestSendToAnEndThatForgot(t *testing.T) {
	for name, c := range map[string]struct {
		restarts uint32
		second   error
		gets     [][2]byte
	}{
		"the firmware ran on":    {0, nil, [][2]byte{{1, 2}}},
		"the firmware restarted": {1, ErrReset, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f, clk, me := newSender(t)
			first := sends(t.Context(), t, f.h, clk, note(1))
			f.step(t)
			second := sends(t.Context(), t, f.h, clk, note(2))
			if err := f.takes(oobAsk(1, askTemperature)); err != nil { // the answer waits, and is dropped
				t.Fatal(err)
			}
			f.h.end()
			for range 2 { // which has this end come as another
				f.meets(t, 7, me, 0)
				f.h.end()
			}
			f.meets(t, 7, me, 0)
			ends(t, "the first", first, ErrUnsure)
			f.h.end()
			_, sent, err := f.connectAt(t, 7, me+1, 0, 1+c.restarts)
			if err != nil {
				t.Fatal(err)
			}
			if got := notes(sent); !slices.Equal(got, c.gets) {
				t.Errorf("the emulator gets %v, want %v", got, c.gets)
			}
			if c.second == nil {
				if err := f.h.take(taken(oobChannel, 1)); err != nil {
					t.Fatal(err)
				}
			}
			ends(t, "the second", second, c.second)
		})
	}
}

// A connection that ends right after the hello leaves open whether the firmware has restarted, and so what became of a message.
func TestSendIsNotSettledByAHello(t *testing.T) {
	f, clk, me := newSender(t)
	message := sends(t.Context(), t, f.h, clk, note(1))
	f.step(t)
	f.h.end()
	f.meets(t, 7, me, 1)
	f.h.end()
	if _, _, err := f.connectAt(t, 7, me, 1, 2); err != nil {
		t.Fatal(err)
	}
	ends(t, "the message", message, ErrUnsure)
}

// The firmware restarts while a message is on its way to it. What the emulator says of the message then counts, as the one that
// runs now may have it.
func TestSendAcrossARestart(t *testing.T) {
	for want, word := range map[error]frame{nil: taken(oobChannel, 1), ErrReset: thrownAway(1)} {
		f, clk, _ := newSender(t)
		message := sends(t.Context(), t, f.h, clk, note(1))
		f.step(t)
		if err := errors.Join(f.h.take(upState(2)), f.h.take(word)); err != nil {
			t.Fatal(err)
		}
		ends(t, "the message", message, want)
	}
}

// fragile is a connection that breaks after a number of reads and writes. Something happens when half of them are left. If the
// firmware has no buffer, it breaks after the next message, as nothing would move any more.
type fragile struct {
	net.Conn
	left    atomic.Int64
	half    int64
	happens func()
	full    bool
}

func (c *fragile) used() {
	switch c.left.Add(-1) {
	case c.half:
		c.happens()
	case 0:
		c.Close()
	}
}

func (c *fragile) Read(b []byte) (int, error) { defer c.used(); return c.Conn.Read(b) }
func (c *fragile) Write(b []byte) (int, error) {
	defer c.used()
	n, err := c.Conn.Write(b)
	for c.full && len(b) > 0 {
		if b[0] == typeOOB {
			c.Close()
		}
		b = b[headerSize+int(binary.LittleEndian.Uint16(b[2:])):]
	}
	return n, err
}

// Connections break at any place, the firmware runs out of buffers and restarts, and each Send tells the truth of its message.
func TestSendsOverManyBreaks(t *testing.T) {
	const callers, each = 6, 12
	message := func(n int) []byte { return []byte{0x0e, 0x30, 3, byte(n >> 8), byte(n)} }
	for name, restarts := range map[string]bool{"the firmware runs on": false, "the firmware restarts": true} {
		t.Run(name, func(t *testing.T) {
			w, b := newWired(t), espitest.NewBus(7)
			noise := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // the same breaks each time
			var results [callers * each]error
			var gs sync.WaitGroup
			done := make(chan struct{})
			for c := range callers {
				gs.Go(func() {
					for i := range each {
						n := c*each + i
						results[n] = w.h.Send(t.Context(), message(n))
					}
				})
			}
			go func() { gs.Wait(); close(done) }()
			for over := false; !over; {
				conn, far := w.pipe()
				n := 1 + noise.Int64N(40)
				weak := &fragile{Conn: conn, half: n / 2, happens: b.Drain}
				weak.left.Store(n)
				if weak.full = noise.IntN(4) == 0; weak.full {
					b.Fill()
				} else if restarts && noise.IntN(4) == 0 {
					weak.happens = b.Restart
				}
				ends := make(chan struct{})
				var both sync.WaitGroup
				both.Go(func() { b.Serve(t, far) })
				both.Go(func() { defer close(ends); _ = w.h.Serve(weak) })
				select {
				case <-ends:
				case <-done: // nobody sends any more, so nothing would break it
					over = true
				}
				conn.Close()
				both.Wait()
				b.Drain()
			}
			came, last := map[int]int{}, [callers]int{}
			for _, m := range b.Answers() {
				n := int(m[6])<<8 | int(m[7])
				if came[n]++; n%each < last[n/each] {
					t.Errorf("%d came after a later one of its caller", n)
				}
				last[n/each] = n % each
			}
			for n, err := range results {
				switch {
				case err == nil && came[n] == 1, errors.Is(err, ErrUnsure) && came[n] <= 1:
				case errors.Is(err, ErrReset) && restarts && came[n] == 0:
				default:
					t.Errorf("the message %d came %d times, and its Send returned %v", n, came[n], err)
				}
			}
		})
	}
}

// What the chipset does not know goes to the program, which may answer, have nothing to say, or not know it either.
func TestAnswer(t *testing.T) {
	f, warnings := newFar(40), 0
	var given [][]byte
	f.h.cfg.Log = loggingTo(func() { warnings++ })
	f.h.cfg.Answer = func(message []byte) ([]byte, bool) {
		given = append(given, message)
		switch message[1] {
		case 0x30:
			return note(message[3]), true
		case 0x31:
			return nil, true
		case 0x32:
			return []byte{1, 2}, true
		}
		return nil, false
	}
	if _, _, err := f.connect(t, 7, 0, 0); err != nil {
		t.Fatal(err)
	}
	number := uint32(0)
	for _, c := range []struct {
		name     string
		packet   []byte
		answer   []byte // the packet, or nil
		given    bool
		warnings int
	}{
		{"an answer has the tag of the request", []byte{0x21, 0x50, 4, 2, 0x30, 1, 9}, append([]byte{0x21, 0x50, 5}, note(9)...),
			true, 0},
		{"nothing to say", []byte{0x21, 0, 4, 2, 0x31, 1, 9}, nil, true, 0},
		{"the chipset's own", []byte{0x21, 0, 4, 2, 1, 1, 0x0f}, []byte{0x21, 0, 5, 0x0e, 1, 2, 3, 40}, false, 0},
		{"an answer that is too short", []byte{0x21, 0, 4, 2, 0x32, 1, 9}, nil, true, 1},
		{"what nobody knows", []byte{0x21, 0, 4, 2, 0x33, 1, 9}, nil, true, 2},
		{"what is no message", []byte{0x22, 0, 4, 2, 0x30, 1, 9}, nil, false, 2},
	} {
		given = nil
		number++
		if err := f.takes(frame{typeOOB, append(binary.LittleEndian.AppendUint32(nil, number), c.packet...)}); err != nil {
			t.Fatal(err)
		}
		var got []byte
		for _, body := range of(f.step(t), typeOOB) {
			got = body[oobPrefix:]
			if err := f.h.take(taken(oobChannel, binary.LittleEndian.Uint32(body))); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(got, c.answer) || warnings != c.warnings {
			t.Errorf("%s: answered by % x with %d warnings so far, want % x and %d", c.name, got, warnings, c.answer, c.warnings)
		}
		if (len(given) == 1) != c.given || c.given && !bytes.Equal(given[0], c.packet[packetHeader:]) {
			t.Errorf("%s: the program was given % x", c.name, given)
		}
	}
}
