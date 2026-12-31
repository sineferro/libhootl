// SPDX-License-Identifier: BSD-3-Clause

package espi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock/clocktest"
	"github.com/sineferro/libhootl/qemu/devices/espi/espitest"
	"github.com/sineferro/libhootl/testing/await"
	"github.com/sineferro/libhootl/testing/isolate"
)

var epoch = time.Date(2031, 2, 9, 23, 4, 5, 0, time.UTC) // a Sunday

// wired is a host and the bus it is played on.
type wired struct {
	t    *testing.T
	h    *Host
	clk  *clocktest.Spy
	path string
	ln   net.Listener

	mu      sync.Mutex
	celsius int
	reads   bool
	logs    await.Output
	ended   error // by which the last Serve of join returned, once that is over
}

func newWired(t *testing.T) *wired {
	t.Helper()
	w := &wired{t: t, clk: clocktest.NewSpy(epoch), path: filepath.Join(isolate.SocketDir(t), "s")}
	w.h = New(Config{Clock: w.clk, Now: w.clk.Now,
		Temperature: func() (int, bool) { w.mu.Lock(); defer w.mu.Unlock(); return w.celsius, w.reads },
		Log:         slog.New(slog.NewTextHandler(&w.logs, nil))})
	ln, err := net.Listen("unix", w.path)
	if err != nil {
		t.Fatal(err)
	}
	w.ln = ln
	t.Cleanup(func() { ln.Close() })
	return w
}

// pipe is a connection of the host's and its far end.
func (w *wired) pipe() (conn, far net.Conn) {
	w.t.Helper()
	conn, err := net.Dial("unix", w.path)
	if err != nil {
		w.t.Fatal(err)
	}
	if far, err = w.ln.Accept(); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { conn.Close(); far.Close() })
	return conn, far
}

// join connects the host to b until the returned func is called, or b cuts it, which over tells.
func (w *wired) join(b *espitest.Bus) (part func(), over <-chan struct{}) {
	w.t.Helper()
	conn, far := w.pipe()
	ended, was := make(chan struct{}), b.Hellos()
	var gs sync.WaitGroup
	gs.Go(func() { b.Serve(w.t, far) })
	gs.Go(func() { defer close(ended); w.ended = w.h.Serve(conn) })
	part = sync.OnceFunc(func() { conn.Close(); gs.Wait() })
	w.t.Cleanup(part)
	b.Await(w.t, "the host's hello", func() bool { return b.Hellos() > was })
	return part, ended
}

func (w *wired) told() string { return w.logs.String() }

// settled waits for the wires to show the computer as it was last set, letting each hold of a reset pass.
func (w *wired) settled(holds int) {
	w.t.Helper()
	if holds > 0 {
		w.clk.AwaitArms(w.t, resetHold, holds)
		w.clk.Advance(resetHold)
	}
	done := make(chan bool, 1)
	go func() { done <- w.h.Settle(w.t.Context()) }()
	select {
	case shown := <-done:
		w.h.mu.Lock()
		on := w.h.connected
		w.h.mu.Unlock()
		if on && !shown {
			w.t.Error("the wires do not show the computer")
		}
	case <-time.After(30 * time.Second):
		w.t.Fatal("the wires never settled")
	}
}

func edges(t *testing.T, b *espitest.Bus, want string) {
	t.Helper()
	all := strings.Fields(want)
	b.Await(t, want, func() bool { return len(b.Edges()) >= len(all) })
	if got := b.Edges(); !slices.Equal(got, all) {
		t.Errorf("the wires went\n%v, want\n%v", got, all)
	}
	b.Clear()
}

const (
	goesUp = "S5=1 S4=1 S3=1 SUS_STAT=1 PLTRST=1"
	cut    = "HOST_RST_WARN=1 SUS_STAT=0 PLTRST=0 S3=0 S4=0 S5=0"
)

func TestHost(t *testing.T) {
	t.Run("the wires", func(t *testing.T) {
		t.Run("the wires follow the computer's power, its resets and its power cycles", func(t *testing.T) {
			w, b := newWired(t), espitest.NewBus(7)
			w.join(b)
			w.settled(0)
			edges(t, b, "SUS_WARN=1")
			if v := b.Register(0x20); v&1 == 0 || v>>16&0x3f != v>>8&0x3f {
				t.Errorf("the wires' channel is configured as %#x", v)
			}
			if v := b.Register(0x30); v&0x701 != 0x301 {
				t.Errorf("the OOB channel is configured as %#x", v)
			}
			w.h.Set(Computer{Power: Starting})
			w.settled(0)
			edges(t, b, "S5=1 S4=1 S3=1")
			w.h.Set(Computer{Power: On})
			w.settled(0)
			edges(t, b, "SUS_STAT=1 PLTRST=1")
			w.h.Set(Computer{Power: On, Resets: 1})
			w.settled(1)
			edges(t, b, "HOST_RST_WARN=1 PLTRST=0 PLTRST=1")
			w.h.Set(Computer{Power: On, Resets: 3, Cycles: 1})
			w.settled(2)
			edges(t, b, cut+" "+goesUp)
			w.h.Set(Computer{Power: Off, Resets: 4, Cycles: 1})
			w.settled(3)
			edges(t, b, cut)
			w.h.Set(Computer{Power: On, Resets: 4, Cycles: 1})
			w.settled(0)
			edges(t, b, goesUp)
		})
		t.Run("a computer that is turned off or cycled as it starts is in its reset already", func(t *testing.T) {
			w, b := newWired(t), espitest.NewBus(7)
			w.h.Set(Computer{Power: Starting})
			w.join(b)
			w.settled(0)
			edges(t, b, "S3=1 S4=1 S5=1 SUS_WARN=1")
			w.h.Set(Computer{Power: Off, Resets: 1})
			w.settled(0)
			edges(t, b, "S3=0 S4=0 S5=0")
			w.h.Set(Computer{Power: Starting, Resets: 1})
			w.settled(0)
			edges(t, b, "S5=1 S4=1 S3=1")
			w.h.Set(Computer{Power: Starting, Resets: 2, Cycles: 1})
			w.settled(0)
			edges(t, b, "S3=0 S4=0 S5=0 S5=1 S4=1 S3=1")
		})
		t.Run("a firmware that acknowledges nothing is waited for within a bound", func(t *testing.T) {
			w, b := newWired(t), espitest.NewBus(7)
			b.Deaf()
			w.h.Set(Computer{Power: On})
			w.join(b)
			w.settled(0)
			b.Clear()
			w.h.Set(Computer{Power: Off})
			b.Await(t, "a warning", func() bool { return len(b.Edges()) == 1 })
			w.clk.AwaitArms(t, stepBound, 2) // that of the computer coming out of its reset was the first
			edges(t, b, "HOST_RST_WARN=1")
			w.clk.Advance(stepBound)
			w.settled(1)
			edges(t, b, strings.TrimPrefix(cut, "HOST_RST_WARN=1 "))
		})
		t.Run("a firmware that is not ready for the wires is not warned", func(t *testing.T) {
			w, b := newWired(t), espitest.NewBus(7)
			b.Unready()
			w.h.Set(Computer{Power: On})
			w.join(b)
			w.settled(0)
			b.Clear()
			w.h.Set(Computer{Power: Off})
			w.settled(1)
			edges(t, b, strings.TrimPrefix(cut, "HOST_RST_WARN=1 "))
		})
	})
	t.Run("a reset", func(t *testing.T) {
		t.Run("a connection tells the levels anew, and nothing that passed before it", func(t *testing.T) {
			w, b := newWired(t), espitest.NewBus(7)
			w.h.Set(Computer{Power: On})
			part, _ := w.join(b)
			w.settled(0)
			part()
			b.Clear()
			w.h.Set(Computer{Power: Off})
			w.h.Set(Computer{Power: On, Resets: 5, Cycles: 2})
			w.settled(0) // no one is connected: nothing waits
			part, _ = w.join(b)
			w.settled(0)
			edges(t, b, "")
			part()
			w.h.Set(Computer{Power: Off, Resets: 6, Cycles: 2})
			w.join(b)
			w.settled(1)
			edges(t, b, "SUS_STAT=0 PLTRST=0 S3=0 S4=0 S5=0")
		})
		t.Run("another controller in its place is told all", func(t *testing.T) {
			w := newWired(t)
			w.h.Set(Computer{Power: On})
			part, _ := w.join(espitest.NewBus(7))
			w.settled(0)
			part()
			b := espitest.NewBus(8)
			w.join(b)
			w.settled(0)
			edges(t, b, goesUp+" SUS_WARN=1")
		})
		t.Run("a firmware that restarts under a running computer finds the wires as they were", func(t *testing.T) {
			w, b := newWired(t), espitest.NewBus(7)
			w.h.Set(Computer{Power: On})
			w.join(b)
			w.settled(0)
			b.Clear()
			b.Restart()
			w.settled(0)
			w.h.Set(Computer{Power: On, Resets: 1})
			w.settled(1)
			edges(t, b, "HOST_RST_WARN=1 PLTRST=0 PLTRST=1")
		})
		t.Run("a message that breaks the protocol ends the connection, and the next one works", func(t *testing.T) {
			for name, raw := range map[string]struct {
				kind byte
				body []byte
			}{
				"an unknown type":         {'Z', []byte{0}},
				"a length no state has":   {'S', []byte{0}},
				"a second hello":          {'H', bytes.Repeat([]byte{1}, 28)},
				"an answer to no message": {'K', []byte{2, 0, 1, 0, 0, 0}},
				"a message out of turn":   {'O', []byte{9, 0, 0, 0, 0x21, 0, 3, 1, 2, 3}},
				"a packet of no length":   {'O', []byte{1, 0, 0, 0, 0x21, 0, 9, 1, 2, 3}},
			} {
				t.Run(name, func(t *testing.T) {
					w, b := newWired(t), espitest.NewBus(7)
					_, over := w.join(b)
					w.settled(0)
					b.Raw(raw.kind, raw.body)
					select {
					case <-over:
					case <-time.After(30 * time.Second):
						t.Fatal("the connection never ended")
					}
					if !errors.Is(w.ended, ErrFrame) || w.told() != "" {
						t.Errorf("Serve = %v, and the log says %q", w.ended, w.told())
					}
					w.join(b)
					w.settled(0)
				})
			}
		})
		t.Run("a request of the host's waits for the reset's end, no longer than its bound", func(t *testing.T) {
			w, b := newWired(t), espitest.NewBus(7)
			w.join(b)
			w.settled(0)
			w.h.Set(Computer{Power: On})
			w.settled(0)
			w.h.Set(Computer{Power: On, Resets: 1})
			done := make(chan struct{})
			go func() { defer close(done); w.h.Settle(t.Context()) }()
			w.clk.AwaitArms(t, resetHold, 1)
			select {
			case <-done:
				t.Fatal("it went on with the computer in its reset")
			default:
			}
			w.clk.Advance(resetHold)
			<-done
			if !b.Up() {
				t.Error("it went on before the computer was out of its reset")
			}
			b.Deaf()
			w.h.Set(Computer{Power: Off})
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if w.h.Settle(ctx) {
				t.Error("a wait that was given up says that the wires show the computer")
			}
		})
	})
}

// A server that is held in its reset keeps its power, which only a cycle takes away.
func TestHeldInReset(t *testing.T) {
	w, b := newWired(t), espitest.NewBus(7)
	w.h.Set(Computer{Power: On})
	w.join(b)
	w.settled(0)
	b.Clear()
	for _, c := range []struct {
		to    Computer
		holds bool
		want  string
	}{
		{Computer{Power: Starting}, true, "HOST_RST_WARN=1 PLTRST=0"},
		{Computer{Power: Starting, Resets: 1}, false, ""},
		{Computer{Power: On, Resets: 1}, false, "PLTRST=1"},
		{Computer{Power: Starting, Resets: 2, Cycles: 1}, true, cut + " S5=1 S4=1 S3=1"},
		{Computer{Power: On, Resets: 2, Cycles: 1}, false, "SUS_STAT=1 PLTRST=1"},
		{Computer{Power: Starting, Resets: 3, Cycles: 1}, true, "HOST_RST_WARN=1 PLTRST=0"},
		{Computer{Power: Off, Resets: 3, Cycles: 1}, false, "SUS_STAT=0 S3=0 S4=0 S5=0"},
	} {
		held := w.clk.Armed(resetHold)
		w.h.Set(c.to)
		if c.holds {
			w.settled(held + 1)
		} else {
			w.settled(0)
		}
		t.Logf("the computer is %+v", c.to)
		edges(t, b, c.want)
	}
}

func TestOOB(t *testing.T) {
	ask := func(command byte) []byte { return []byte{0x21, 0x50, 4, 0x02, command, 1, 0x0f} }
	up := func(t *testing.T) (*wired, *espitest.Bus) {
		t.Helper()
		w, b := newWired(t), espitest.NewBus(7)
		w.join(b)
		w.settled(0)
		return w, b
	}
	// answered is the last of n answers, once they are there.
	answered := func(t *testing.T, b *espitest.Bus, n int) []byte {
		t.Helper()
		b.Await(t, "an answer", func() bool { return len(b.Answers()) >= n })
		return b.Answers()[n-1]
	}
	t.Run("what the chipset is asked", func(t *testing.T) {
		t.Run("the chipset's temperature is the machine's as it is asked for", func(t *testing.T) {
			w, b := up(t)
			for i, c := range []struct {
				celsius int
				reads   bool
				want    byte
			}{{47, true, 47}, {52, true, 52}, {52, false, 0xff}, {-3, true, 0}, {300, true, 127}} {
				w.mu.Lock()
				w.celsius, w.reads = c.celsius, c.reads
				w.mu.Unlock()
				b.Send(t, ask(1))
				if got, want := answered(t, b, i+1), []byte{0x21, 0x50, 5, 0x0e, 1, 2, 3, c.want}; !bytes.Equal(got, want) {
					t.Errorf("of %+v the chipset answered % x, want % x", c, got, want)
				}
			}
		})
		t.Run("the chipset's clock is the computer's", func(t *testing.T) {
			_, b := up(t)
			b.Send(t, ask(2))
			want := []byte{0x21, 0x50, 12, 0x0e, 2, 9, 3, 2, 0x05, 0x04, 0x23, 1, 0x09, 0x02, 0x31}
			if got := answered(t, b, 1); !bytes.Equal(got, want) {
				t.Errorf("the chipset answered % x, want % x", got, want)
			}
		})
		t.Run("what a chipset does not know is taken and gets no answer", func(t *testing.T) {
			w, b := up(t)
			for _, packet := range [][]byte{ask(9), {0x21, 0, 4, 0x20, 1, 1, 0x0f},
				{0x21, 0, 5, 0x02, 1, 2, 0x0f, 0}, {0x21, 0, 3, 2, 1, 0},
				{0x22, 0, 4, 2, 1, 1, 0x0f}} {
				b.Send(t, packet)
			}
			b.Send(t, ask(1))
			answered(t, b, 1)
			if n := len(b.Answers()); n != 1 {
				t.Errorf("%d answers, want the one to what it knows", n)
			}
			if got := w.told(); strings.Count(got, "level=WARN") != 1 || !strings.Contains(got, "does not know") {
				t.Errorf("the log says %q, want one line", got)
			}
		})
		t.Run("an answer waits for a firmware that has yet to be ready", func(t *testing.T) {
			w, b := newWired(t), espitest.NewBus(7)
			b.Unready()
			w.join(b)
			w.settled(0)
			b.Send(t, ask(1))
			b.Await(t, "the request taken", func() bool { return !b.Waiting() })
			if n := len(b.Answers()); n != 0 {
				t.Fatalf("%d answers to a firmware that is not ready", n)
			}
			b.Ready()
			answered(t, b, 1)
		})
	})
}

// calling is a log that calls the program for each line.
type calling struct {
	slog.Handler
	do func()
}

func (c calling) Handle(ctx context.Context, r slog.Record) error {
	c.do()
	return c.Handler.Handle(ctx, r)
}

func loggingTo(do func()) *slog.Logger {
	return slog.New(calling{slog.NewTextHandler(io.Discard, nil), do})
}

// The functions of a Config may call the Host that calls them.
func TestFunctionsCallTheHost(t *testing.T) {
	w, b := newWired(t), espitest.NewBus(7)
	var h *Host
	resets := uint64(0) // only Serve's goroutine calls the functions
	call := func() {
		resets++
		h.Set(Computer{Power: On, Resets: resets})
		h.Readied()
	}
	h = New(Config{Clock: w.clk, Temperature: func() (int, bool) { call(); return 40, true },
		Now: func() time.Time { call(); return epoch },
		Log: slog.New(calling{slog.NewTextHandler(&w.logs, nil), call})})
	w.h = h
	_, over := w.join(b)
	w.settled(0)
	for i, command := range []byte{1, 2, 9} {
		b.Send(t, []byte{0x21, 0x50, 4, 0x02, command, 1, 0x0f})
		b.Await(t, "an answer to what the chipset knows", func() bool { return len(b.Answers()) >= min(i+1, 2) })
	}
	b.Raw('Z', []byte{0})
	<-over
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.want.Resets != 3 || strings.Count(w.told(), "level=WARN") != 1 {
		t.Errorf("the functions were called %d times, and the log says %q", h.want.Resets, w.told())
	}
}

// The zero Config serves: the chipset has no reading and tells the time of its clock.
func TestZeroConfig(t *testing.T) {
	h, b := New(Config{}), espitest.NewBus(7)
	if h.Settle(t.Context()) {
		t.Error("the wires show a computer where no emulator is connected")
	}
	path := filepath.Join(isolate.SocketDir(t), "s")
	b.Listen(t, path)
	near, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	go func() { defer close(served); h.Serve(near) }()
	defer func() { near.Close(); <-served }()
	h.Set(Computer{Power: On})
	b.Await(t, "a computer that is on", b.Up)
	for i, command := range []byte{1, 2} {
		b.Send(t, []byte{0x21, 0x50, 4, 0x02, command, 1, 0x0f})
		b.Await(t, "an answer", func() bool { return len(b.Answers()) > i })
	}
	if got := b.Answers(); got[0][len(got[0])-1] != 0xff || len(got[1]) <= len(got[0]) {
		t.Errorf("the chipset answers % x", got)
	}
}

// The connection may end in the middle of a message, which is an error, or between two.
func TestEndOfTheConnection(t *testing.T) {
	for name, c := range map[string]struct {
		sends []byte
		want  error
	}{
		"between two messages": {hello{version: version, id: 7}.frame().append(nil), nil},
		"within a head":        {[]byte{typeHello}, io.ErrUnexpectedEOF},
		"within a body":        {[]byte{typeHello, 0, helloSize, 0}, io.ErrUnexpectedEOF},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWired(t)
			conn, far := w.pipe()
			if _, err := far.Write(c.sends); err != nil {
				t.Fatal(err)
			}
			if err := far.(*net.UnixConn).CloseWrite(); err != nil {
				t.Fatal(err)
			}
			if err := w.h.Serve(conn); !errors.Is(err, c.want) || w.told() != "" {
				t.Errorf("Serve = %v, want %v, and the log says %q", err, c.want, w.told())
			}
		})
	}
}

// FuzzHost has the host read what an emulator writes, a byte before each message saying what happens before it: the computer
// changes, time passes or the connection is made anew.
func FuzzHost(f *testing.F) {
	join := func(parts ...frame) (out []byte) {
		for i, p := range parts {
			out = p.append(append(out, byte(i)))
		}
		return out
	}
	hi := hello{version: version, id: 7}.frame()
	f.Add(join(hi, upState(1), oobAsk(1, askTemperature), oobAsk(2, askClock), taken(oobChannel, 1), taken(oobChannel, 2)))
	f.Add(join(hi, upState(1), frame{typeWires, []byte{groupFirmware, 0x88}}, upState(2), oobAsk(1, 9)))
	f.Add(join(hi, upState(1), hi, upState(1), taken(flashChannel, 1)))
	f.Add(join(hi, upState(1), flashFrame(1, flashAsk(0, 3, 0, 0x1000)), taken(flashChannel, 1),
		flashFrame(2, flashAsk(1, 4, 2, 0x10, 0x55, 0xaa)), taken(flashChannel, 2)))
	f.Add(join(hi, upState(1), flashFrame(1, flashAsk(2, 0, 2, 0x4321)), upState(2), flashFrame(2, flashAsk(0, 0, 9, 1<<32-1))))
	f.Add(join(hi, upState(1), flashFrame(1, flashAsk(0x0f, 0, 1, 0))))
	f.Fuzz(func(t *testing.T, script []byte) {
		w, rom := newFar(40), numbered()
		w.h.cfg.Flash = &Flash{Chip: rom, Size: chipSize}
		w.h.begin()
		in, waiting := bytes.NewReader(script), [channels]int{}
		for range 256 {
			act, err := in.ReadByte()
			if err != nil {
				return
			}
			switch act & 7 {
			case 0, 1, 2:
				w.h.Set(Computer{Power: Power(act & 3), Resets: uint64(act >> 4), Cycles: uint64(act >> 6)})
			case 3:
				w.now = w.now.Add(time.Duration(act) * 10 * time.Millisecond)
			case 4:
				w.h.end()
				w.h.begin()
				waiting = [channels]int{}
			case 5:
				w.h.queue(note(act))
			}
			m, err := readFrame(in)
			if err == nil {
				err = w.h.take(m)
			}
			if err != nil {
				w.h.end()
				w.h.begin()
				waiting = [channels]int{}
			} else if m.kind == typeTaken {
				waiting[m.body[0]-2]--
			}
			w.h.work()
			out := w.step(t)
			waiting[oobChannel] += len(of(out, typeOOB))
			waiting[flashChannel] += len(of(out, typeFlash))
			if max(waiting[0], waiting[1]) > 1 || len(w.h.answers) > maxAnswers {
				t.Fatalf("%d messages not taken, and %d answers waiting", waiting, len(w.h.answers))
			}
			for _, body := range of(out, typeFlash) {
				if len(body) > maxFlash {
					t.Fatalf("a completion of %d bytes", len(body))
				}
			}
			if _, due := w.h.step(w.now); !due.IsZero() && (!due.After(w.now) || due.After(w.now.Add(stepBound))) {
				t.Fatalf("it waits from %v until %v", w.now, due)
			}
		}
	})
}
