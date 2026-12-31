// SPDX-License-Identifier: BSD-3-Clause

package inband

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/devices/i2c"
)

// raw is the message of these bytes.
func raw(b []byte) Message {
	r, err := ipmi.ParseRequest(b)
	if err != nil {
		panic(err)
	}
	return Message{Request: r}
}

// deviceID asks for the controller's ID.
var deviceID = raw([]byte{6 << 2, 1})

// ssifFirmware is the controller's end, a part on its bus. It takes each message, and gives the answer in blocks.
type ssifFirmware struct {
	mu       sync.Mutex
	answer   func(message []byte) []byte
	refuses  map[string]int // how often it refuses a start to write, a byte written and a start to read, before it takes one
	empty    int            // how many reads find no answer
	silent   int            // the start, counted from 1, that is never answered
	long     bool           // a block says that it is longer than one is
	busy     int            // how many starts to read it refuses once it has a message
	later    int            // how many starts to read a later block of its answer it refuses
	lost     int            // the byte written, counted from 1, at which the connection ends
	starts   int
	written  int
	reads    []time.Time // the starts to read that it refused by busy or later
	messages [][]byte
	unread   int // the messages that came while an answer was left to read

	wrote, message, left, block []byte
	more                        byte
	gone                        func() // lets the next connection be served
}

func (f *ssifFirmware) refuse(what string) bool {
	f.refuses[what]--
	return f.refuses[what] >= 0
}

func (f *ssifFirmware) Start(read bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.starts++; f.starts == f.silent {
		f.gone()
		f.mu.Unlock()
		defer f.mu.Lock()
		time.Sleep(time.Minute)
		runtime.Goexit() // the host has another connection by now
	}
	if !read {
		f.wrote = nil
		return !f.refuse("write")
	}
	if f.refuse("read") {
		return false
	}
	if f.left != nil && f.busy > 0 {
		f.busy--
		f.reads = append(f.reads, time.Now())
		return false
	}
	if f.wrote[0] == readMore && f.later > 0 {
		f.later--
		f.reads = append(f.reads, time.Now())
		return false
	}
	f.block = f.next(f.wrote[0])
	f.wrote = nil
	return true
}

func (f *ssifFirmware) Write(b byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.written++; f.written == f.lost {
		runtime.Goexit()
	}
	if f.refuse("byte") {
		return false
	}
	f.wrote = append(f.wrote, b)
	return true
}

func (f *ssifFirmware) Read() byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.block) == 0 {
		return 0xff
	}
	b := f.block[0]
	f.block = f.block[1:]
	return b
}

func (f *ssifFirmware) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	w := f.wrote
	f.wrote = nil
	if len(w) < 2 || int(w[1]) != len(w)-2 {
		return
	}
	if w[0] == writeOnly || w[0] == writeFirst {
		f.message = nil
	}
	f.message = append(f.message, w[2:]...)
	if w[0] == writeOnly || w[0] == writeLast {
		f.messages = append(f.messages, f.message)
		if len(f.left) > 0 {
			f.unread++
		}
		f.left = f.answer(f.message)
	}
}

func (f *ssifFirmware) next(cmd byte) []byte {
	take := func(n int, head ...byte) []byte {
		n = min(n, len(f.left))
		out := append([]byte{byte(len(head) + n)}, append(head, f.left[:n]...)...)
		f.left = f.left[n:]
		return out
	}
	switch {
	case f.left == nil:
		return []byte{0}
	case f.empty > 0:
		f.empty--
		return []byte{0}
	case f.long:
		return []byte{maxBlock + 1}
	case cmd == readFirst && len(f.left) <= maxBlock:
		return take(maxBlock)
	case cmd == readFirst:
		f.more = 0
		return take(30, 0, 1)
	case len(f.left) <= 31:
		return take(31, 0xff)
	}
	f.more++
	return take(31, f.more-1)
}

// echo answers with the data of the message.
func echo(m []byte) []byte { return append([]byte{(m[0]>>2 + 1) << 2, m[1], 0}, m[2:]...) }

// echoed says whether got is the answer that echo gives.
func echoed(got ipmi.Answer, message []byte) bool {
	return got.Completion == 0 && bytes.Equal(got.Data, message[2:])
}

// on is a host on the bus of f. As in QEMU, a connection is served once the one before it has ended: nothing answers the stop of
// a transfer, so the host may connect again before f has seen it.
func on(f *ssifFirmware) (h *SSIF, dials *int) {
	if f.refuses == nil {
		f.refuses = map[string]int{}
	}
	if f.answer == nil {
		f.answer = echo
	}
	dials = new(int)
	before := make(chan struct{})
	close(before)
	return &SSIF{Address: 0x10, Dial: func(context.Context) (net.Conn, error) {
		*dials++
		near, far := net.Pipe()
		ended, last := make(chan struct{}), before
		before = ended
		go func() {
			defer far.Close()
			gone := sync.OnceFunc(func() { close(ended) })
			defer gone()
			<-last
			f.mu.Lock()
			f.gone = gone
			f.mu.Unlock()
			_ = i2c.Serve(far, f)
		}()
		return near, nil
	}}, dials
}

func TestSSIF(t *testing.T) {
	// The first answer is changed at a byte: to that of another netfn or command.
	other := func(at int, by byte) func(m []byte) []byte {
		wrong := 0
		return func(m []byte) []byte {
			out := echo(m)
			if wrong++; wrong == 1 {
				out[at] += by
			}
			return out
		}
	}
	for _, c := range []struct {
		name  string
		f     *ssifFirmware
		data  int
		want  error
		sends int
		dials int
		took  time.Duration // at least, and at most a second more
	}{
		{"one block each way", &ssifFirmware{}, 29, nil, 1, 1, 0},
		{"an answer of more than one", &ssifFirmware{}, 30, nil, 1, 1, 0},
		{"more than one each way", &ssifFirmware{}, 200, nil, 1, 1, 0},
		{"refused bytes are sent again", &ssifFirmware{refuses: map[string]int{"write": 20, "byte": 20}}, 9, nil, 1, 1, 0},
		{"no answer to give at first", &ssifFirmware{refuses: map[string]int{"read": 2}}, 9, nil, 1, 1, 0},
		{"a read that came too early", &ssifFirmware{empty: 1}, 9, nil, 2, 1, 3 * time.Second},
		{"an answer to another command", &ssifFirmware{answer: other(1, 1)}, 9, nil, 2, 1, 3 * time.Second},
		{"an answer to another netfn", &ssifFirmware{answer: other(0, 2<<2)}, 9, nil, 2, 1, 3 * time.Second},
		{"no answer, ever", &ssifFirmware{answer: func([]byte) []byte { return nil }}, 9, ErrStalled, 5, 1, 12 * time.Second},
		{"answers to another command, ever", &ssifFirmware{answer: func(m []byte) []byte { return echo([]byte{m[0], m[1] + 1}) }},
			9, ErrRules, 5, 1, 12 * time.Second},
		{"a byte that is never answered", &ssifFirmware{silent: 4}, 9, nil, 1, 2, 2 * time.Second},
		{"a connection that ends midway", &ssifFirmware{lost: 5}, 9, nil, 1, 2, 3 * time.Second},
		{"work that lasts until the last poll", &ssifFirmware{busy: 79}, 9, nil, 1, 1, 18810 * time.Millisecond},
		{"work that lasts longer", &ssifFirmware{busy: 80}, 9, ErrStalled, 1, 1, 18810 * time.Millisecond},
		{"nothing at the address", &ssifFirmware{refuses: map[string]int{"write": 1 << 30}}, 9, ErrUntaken, 0, 1,
			12 * time.Second},
		{"a controller that takes no read", &ssifFirmware{refuses: map[string]int{"read": 1 << 30}}, 9, ErrNoRead, 0, 1, 0},
		{"a block that is too long", &ssifFirmware{long: true}, 9, ErrRules, 1, 1, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, dials := on(c.f)
				defer h.Close()
				message := append([]byte{6 << 2, 1}, bytes.Repeat([]byte{7}, c.data)...)
				from := time.Now()
				got, err := h.Exchange(t.Context(), raw(message))
				took := time.Since(from)
				if !errors.Is(err, c.want) || errors.Is(err, ErrUntaken) != (c.want == ErrUntaken) {
					t.Fatalf("Exchange = %v, want %v", err, c.want)
				}
				if err == nil && !echoed(got, message) {
					t.Errorf("it answers %+v", got)
				}
				if took < c.took || took > c.took+time.Second {
					t.Errorf("it took %v, want %v", took, c.took)
				}
				h.Close()
				time.Sleep(2 * time.Minute) // for the firmware's end to be over
				if len(c.f.messages) != c.sends || *dials != c.dials {
					t.Errorf("it sent %d messages over %d connections, want %d and %d", len(c.f.messages), *dials,
						c.sends, c.dials)
				}
				for _, m := range c.f.messages {
					if !bytes.Equal(m, message) {
						t.Errorf("the controller got % x", m)
					}
				}
			})
		})
	}
}

// The controller is asked for its answer after ever longer waits, up to a bound, which start anew with each message.
func TestSSIFPolls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &ssifFirmware{busy: 9}
		h, _ := on(f)
		defer h.Close()
		for range 2 {
			f.reads, f.busy = nil, 9
			if _, err := h.Exchange(t.Context(), deviceID); err != nil {
				t.Fatal(err)
			}
			var waits []time.Duration
			for i, at := range f.reads[1:] {
				waits = append(waits, at.Sub(f.reads[i])/time.Millisecond)
			}
			if want := []time.Duration{10, 20, 40, 80, 160, 250, 250, 250}; !slices.Equal(waits, want) {
				t.Errorf("the waits are %d ms, want %d", waits, want)
			}
		}
	})
}

// A later block that is refused is asked for again after a wait, as the first is, and the message is not sent again.
func TestSSIFLaterBlockRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &ssifFirmware{later: 3}
		h, _ := on(f)
		defer h.Close()
		message := append([]byte{6 << 2, 1}, bytes.Repeat([]byte{7, 8, 9}, 40)...)
		from := time.Now()
		if got, err := h.Exchange(t.Context(), raw(message)); err != nil || !echoed(got, message) {
			t.Errorf("it answers %+v, %v", got, err)
		}
		if took := time.Since(from); took != 70*time.Millisecond || len(f.messages) != 1 || len(f.reads) != 3 {
			t.Errorf("it took %v, %d messages and %d refused reads, want 70ms, 1 and 3", took, len(f.messages), len(f.reads))
		}
	})
}

// A controller that took a read once is never found to take none, however the message ended on which it still works. The next
// message waits for it, and is not given the answer to the one before.
func TestSSIFBusy(t *testing.T) {
	const second = time.Second
	ended := func(h *SSIF, message []byte, _ *ssifFirmware) error {
		ctx, cancel := context.WithTimeout(context.Background(), second)
		defer cancel()
		_, err := h.Exchange(ctx, raw(message))
		return err
	}
	for _, c := range []struct {
		name string
		end  func(h *SSIF, message []byte, f *ssifFirmware) error
	}{
		{"the context ends", ended},
		{"the context ends, and the bus is given to others", func(h *SSIF, message []byte, f *ssifFirmware) error {
			err := ended(h, message, f)
			h.Close()
			return err
		}},
		{"the patience ends", func(h *SSIF, message []byte, _ *ssifFirmware) error {
			_, err := h.Exchange(context.Background(), raw(message))
			return err
		}},
		{"a step is not answered", func(h *SSIF, message []byte, f *ssifFirmware) error {
			f.silent = f.starts + 5
			_, err := h.Exchange(context.Background(), raw(message))
			return err
		}},
	} {
		for _, monitored := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, monitor %v", c.name, monitored), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := &ssifFirmware{busy: 1 << 30}
					h, _ := on(f)
					defer h.Close()
					if monitored {
						h.Monitor = newQEMU(t).client
					}
					// The answers are of several blocks, and differ only in their data.
					message := func(b byte) []byte { return append([]byte{6 << 2, 1}, bytes.Repeat([]byte{b}, 90)...) }
					if err := c.end(h, message(1), f); !errors.Is(err, ErrStalled) || errors.Is(err, ErrUntaken) {
						t.Fatalf("the first message ends with %v, want ErrStalled", err)
					}
					from := time.Now()
					_, err := h.Exchange(t.Context(), raw(message(2)))
					took := time.Since(from)
					if !errors.Is(err, ErrStalled) || errors.Is(err, ErrUntaken) || len(f.messages) != 1 ||
						took < ssifTime-second || took > ssifTime {
						t.Errorf("while it is busy: %v after %d messages and %v, want ErrStalled after 1 and %v", err,
							len(f.messages), took, ssifTime)
					}
					time.Sleep(time.Hour)
					f.mu.Lock()
					f.busy = 3
					f.mu.Unlock()
					got, err := h.Exchange(t.Context(), raw(message(3)))
					if err != nil || !echoed(got, message(3)) {
						t.Errorf("then it answers %+v, %v", got, err)
					}
					if len(f.messages) != 2 || f.unread != 0 {
						t.Errorf("%d messages, %d of them before an answer was read, want 2 and none", len(f.messages), f.unread)
					}
				})
			})
		}
	}
}

// A connection that ends while the controller works costs only another connection.
func TestSSIFLostWhileBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &ssifFirmware{busy: 40, silent: 7}
		h, dials := on(f)
		defer h.Close()
		message := []byte{6 << 2, 1, 5}
		got, err := h.Exchange(t.Context(), raw(message))
		if err != nil || !echoed(got, message) || len(f.messages) != 1 ||
			*dials != 2 {
			t.Errorf("it answers %+v, %v after %d messages and %d dials, want its answer after 1 and 2", got, err,
				len(f.messages), *dials)
		}
		h.Close()
		time.Sleep(2 * time.Minute) // for the firmware's end to be over
	})
}

// A controller that refuses its address while it is busy is waited for too, and not only one that refuses the read.
func TestSSIFBusyRefusesItsAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := new(ssifFirmware)
		h, _ := on(f)
		defer h.Close()
		message := []byte{6 << 2, 1}
		if _, err := h.Exchange(t.Context(), raw(message)); err != nil {
			t.Fatal(err)
		}
		h.Close()
		// It refuses its address, and once it has the message, the first read of the answer.
		f.refuses["write"] = 10
		f.answer = func(m []byte) []byte { f.busy = 1; return echo(m) }
		from := time.Now()
		if _, err := h.Exchange(t.Context(), raw(message)); err != nil || time.Since(from) != 1570*time.Millisecond {
			t.Errorf("Exchange = %v after %v, want an answer after 10 longer and longer waits, and a short one", err,
				time.Since(from))
		}
	})
}

// The patience for a busy controller starts anew with each time that the message is sent.
func TestSSIFBusyBeforeAResend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &ssifFirmware{empty: 1, lost: 8} // a byte of the second time
		h, _ := on(f)
		defer h.Close()
		dial, dials := h.Dial, 0
		h.Dial = func(ctx context.Context) (net.Conn, error) {
			if dials++; dials == 2 {
				f.refuses["write"] = 3
			}
			return dial(ctx)
		}
		message := Message{Request: deviceID.Request, Patience: time.Second}
		if _, err := h.Exchange(t.Context(), message); err != nil || dials != 2 {
			t.Errorf("Exchange = %v after %d dials, want an answer after 2", err, dials)
		}
	})
}

// What is wrong with the answer to an earlier message is nothing to the next one.
func TestSSIFDropsABrokenAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &ssifFirmware{left: []byte{1, 2}}
		h, _ := on(f)
		defer h.Close()
		if _, err := h.Exchange(t.Context(), deviceID); err != nil || f.unread != 0 {
			t.Errorf("Exchange = %v, with %d answers unread", err, f.unread)
		}
	})
}

// An answer is looked for before a message only where one can be left: at the start, and after a message that was sent twice.
func TestSSIFDropsALateAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := new(ssifFirmware)
		h, _ := on(f)
		defer h.Close()
		message := []byte{6 << 2, 1}
		starts := func(want int) {
			t.Helper()
			before := f.starts
			if _, err := h.Exchange(t.Context(), raw(message)); err != nil || f.starts-before != want {
				t.Errorf("Exchange = %v by %d starts, want %d", err, f.starts-before, want)
			}
		}
		starts(5)
		starts(3)
		f.empty = 1
		starts(6)
		f.mu.Lock()
		f.left, f.unread = echo(message), 0 // the answer to the first of the two
		f.mu.Unlock()
		if starts(5); f.unread != 0 {
			t.Error("the late answer was left for the next message")
		}
		starts(3)
	})
}

// A message is not sent to a controller that restarted since it was first sent, where a monitor tells of that.
func TestSSIFRestartDuringAMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, message := newQEMU(t), []byte{6 << 2, 1}
		restarts := true
		f := &ssifFirmware{answer: func(m []byte) []byte {
			if !restarts {
				return echo(m)
			}
			q.restart()
			restarts = false
			return nil
		}}
		h, _ := on(f)
		defer h.Close()
		h.Monitor = q.client
		q.restart() // one before the message is nothing to it
		from := time.Now()
		_, err := h.Exchange(t.Context(), raw(message))
		if !errors.Is(err, ErrRestarted) || len(f.messages) != 1 || time.Since(from) != 0 {
			t.Errorf("Exchange = %v after %d messages and %v, want ErrRestarted at once after 1", err, len(f.messages),
				time.Since(from))
		}
		if got, err := h.Exchange(t.Context(), raw(message)); err != nil || !echoed(got, message) {
			t.Errorf("the next message is answered by %+v, %v", got, err)
		}
		restarts, h.Monitor = true, nil
		if _, err := h.Exchange(t.Context(), raw(message)); err != nil || len(f.messages) != 4 {
			t.Errorf("without a monitor: %v after %d messages, want none after 4", err, len(f.messages))
		}
	})
}

// A message sent once reaches the controller at most once, whatever becomes of the answer, for which it is asked until its
// patience ends.
func TestSSIFOnce(t *testing.T) {
	for _, c := range []struct {
		name     string
		f        *ssifFirmware
		patience time.Duration
		want     error
		messages int
		took     time.Duration
	}{
		{"a read that came too early", &ssifFirmware{empty: 2}, 0, nil, 1, 30 * time.Millisecond},
		{"refused at first", &ssifFirmware{refuses: map[string]int{"write": 60}}, 0, nil, 1, 3 * time.Second},
		{"an answer that is lost", &ssifFirmware{silent: 5}, 0, nil, 1, 2010 * time.Millisecond},
		{"a last byte whose fate nobody knows", &ssifFirmware{lost: 6}, time.Second, ErrStalled, 0, 810 * time.Millisecond},
		{"a byte before it", &ssifFirmware{lost: 5}, time.Second, nil, 1, 3 * time.Second},
		{"a later block of the message", &ssifFirmware{lost: 37}, time.Second, nil, 1, 3 * time.Second},
		{"answers to another message", &ssifFirmware{answer: func([]byte) []byte { return make([]byte, 40) }}, time.Second,
			ErrRules, 1, 810 * time.Millisecond},
		{"more patience than usual", &ssifFirmware{busy: 200}, time.Minute, nil, 1, 49060 * time.Millisecond},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, _ := on(c.f)
				message, from := []byte{6 << 2, 1, 5}, time.Now()
				if c.f.lost > maxBlock {
					message = append(message, make([]byte, maxBlock)...)
				}
				got, err := h.Exchange(t.Context(), Message{raw(message).Request, c.patience, true})
				took := time.Since(from)
				h.Close()
				time.Sleep(2 * time.Minute) // for the firmware's end to be over
				if !errors.Is(err, c.want) || err == nil && !echoed(got, message) {
					t.Errorf("it answers %+v, %v", got, err)
				}
				if len(c.f.messages) != c.messages || took != c.took {
					t.Errorf("the controller got %d messages in %v, want %d in %v", len(c.f.messages), took, c.messages, c.took)
				}
			})
		})
	}
}

// A controller that refused to be read is not asked again until it has restarted, where a monitor tells of that.
func TestSSIFAfterARestart(t *testing.T) {
	message := []byte{6 << 2, 1}
	refused := func(h *SSIF, f *ssifFirmware, starts int) {
		t.Helper()
		if _, err := h.Exchange(t.Context(), raw(message)); !errors.Is(err, ErrNoRead) || f.starts != starts {
			t.Fatalf("Exchange = %v after %d starts, want ErrNoRead after %d", err, f.starts, starts)
		}
	}
	answered := func(h *SSIF) {
		t.Helper()
		if got, err := h.Exchange(t.Context(), raw(message)); err != nil || !echoed(got, message) {
			t.Errorf("then it answers %+v, %v", got, err)
		}
	}
	f := &ssifFirmware{refuses: map[string]int{"read": 3}}
	h, _ := on(f)
	defer h.Close()
	q := newQEMU(t)
	h.Monitor = q.client
	refused(h, f, 6)
	refused(h, f, 6)
	q.restart()
	answered(h)
	f.refuses["read"] = 1 << 30
	q.restart()
	refused(h, f, f.starts+6) // the reads that it took before say nothing now, though the connection is the same

	f = &ssifFirmware{refuses: map[string]int{"read": 6}}
	h, _ = on(f)
	defer h.Close()
	refused(h, f, 6)
	refused(h, f, 12)
	answered(h)
}

// A controller that refused to be read may have been busy with somebody else's message, so it is asked again after a while.
func TestSSIFAsksARefuserAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &ssifFirmware{refuses: map[string]int{"read": 3}}
		h, _ := on(f)
		defer h.Close()
		h.Monitor = newQEMU(t).client
		message := []byte{6 << 2, 1}
		for _, wait := range []time.Duration{0, ssifTime - 1} {
			time.Sleep(wait)
			if _, err := h.Exchange(t.Context(), raw(message)); !errors.Is(err, ErrNoRead) || f.starts != 6 {
				t.Fatalf("Exchange = %v after %d starts, want ErrNoRead after 6", err, f.starts)
			}
		}
		time.Sleep(time.Nanosecond)
		if _, err := h.Exchange(t.Context(), raw(message)); err != nil {
			t.Errorf("after that time: %v", err)
		}
	})
}

func TestSSIFCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		h, _ := on(&ssifFirmware{empty: 9})
		if _, err := h.Exchange(ctx, deviceID); !errors.Is(err, ErrStalled) ||
			!errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Exchange = %v", err)
		}
		if _, err := h.Exchange(t.Context(), raw(make([]byte, 256))); !errors.Is(err, ErrLength) {
			t.Errorf("a message that is too long gives %v", err)
		}
		gone := errors.New("gone")
		h.Dial = func(context.Context) (net.Conn, error) { return nil, gone }
		if _, err := h.Exchange(t.Context(), deviceID); !errors.Is(err, gone) {
			t.Errorf("a bus that is not there gives %v", err)
		}
	})
}
