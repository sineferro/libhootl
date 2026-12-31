// SPDX-License-Identifier: BSD-3-Clause

package inband

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// btFirmware is the controller's end of the interface, with the registers between. It takes a message as the host's attention
// comes, and gives its answers one after the other, each once the host has read the one before.
type btFirmware struct {
	mu      sync.Mutex
	off     bool            // the interface is not on
	deaf    int             // how many messages it does not take
	stalls  time.Duration   // before it takes a message
	thinks  []time.Duration // before the answers to each message; the last is for all after it too
	forgets int             // how many messages it takes and never answers
	answers func(message []byte) [][]byte
	first   []byte // an answer to an earlier message, which the host has to read before it takes the next
	quits   bool   // it takes a message, and the interface is off
	breaks  int    // the access that ends in errBroken

	ctrl     byte
	in, out  []byte
	read     int
	waiting  [][]byte
	held     bool // a message waits until first is read
	accesses int
	requests [][]byte
	cleared  int // how often the host cleared the attention of an event
}

// repeats answers with the data of the message.
func repeats(message []byte) [][]byte { return [][]byte{answerTo(message, message[4:]...)} }

func answerTo(message []byte, data ...byte) []byte {
	return append([]byte{byte(4 + len(data)), message[1] | 1<<2, message[2], message[3], 0}, data...)
}

func (f *btFirmware) access() error {
	if f.accesses++; f.accesses == f.breaks {
		return errBroken
	}
	return nil
}

func (f *btFirmware) get(_ context.Context, r register) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.off:
		return 0xff, f.access()
	case r == btCtrl:
		return uint32(f.ctrl), f.access()
	case f.read >= len(f.out):
		return 0, f.access()
	}
	if f.ctrl&0x40 == 0 {
		return 0, errors.New("the host reads and is not busy")
	}
	f.read++
	return uint32(f.out[f.read-1]), f.access()
}

func (f *btFirmware) set(_ context.Context, r register, v uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := byte(v)
	switch {
	case f.off:
	case r == btData && f.ctrl&0x84 != 0:
		return errors.New("the host writes over a message")
	case r == btData:
		f.in = append(f.in, b)
	default:
		if b&0x01 != 0 {
			f.in = nil
		}
		if b&0x02 != 0 {
			f.read = 0
		}
		if b&0x10 != 0 {
			f.cleared++
		}
		f.ctrl = f.ctrl&^(b&0x18) ^ b&0x40
		if b&0x04 != 0 {
			f.ctrl |= 0x04
			if f.held = f.first != nil; f.held {
				f.waiting, f.first = append(f.waiting, f.first), nil
			} else {
				f.after(f.stalls, f.take)
			}
		}
		f.give()
		if f.held && f.ctrl&0x48 == 0 {
			f.held = false
			f.take()
		}
	}
	return f.access()
}

func (f *btFirmware) after(d time.Duration, do func()) {
	if d == 0 {
		do()
		return
	}
	time.AfterFunc(d, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		do()
	})
}

func (f *btFirmware) take() {
	if f.deaf > 0 {
		f.deaf--
		return
	}
	f.ctrl &^= 0x04
	f.requests, f.off = append(f.requests, f.in), f.quits
	if f.forgets > 0 {
		f.forgets--
		return
	}
	message, thinks := f.in, time.Duration(0)
	if len(f.thinks) > 0 {
		thinks = f.thinks[min(len(f.requests), len(f.thinks))-1]
	}
	f.after(thinks, func() { f.waiting = append(f.waiting, f.answers(message)...); f.give() })
}

// give writes the next answer where the host has read the last.
func (f *btFirmware) give() {
	if len(f.waiting) > 0 && f.ctrl&0x48 == 0 {
		f.out, f.waiting = f.waiting[0], f.waiting[1:]
		f.ctrl |= 0x08
	}
}

func in(d ...time.Duration) []time.Duration { return d }

func TestBT(t *testing.T) {
	late := func(message []byte) [][]byte { // the answer to one before, and then its own
		old := answerTo(message, 1, 2, 3)
		old[2]--
		return append([][]byte{old}, repeats(message)...)
	}
	of := func(change func([]byte)) func([]byte) [][]byte {
		return func(message []byte) [][]byte { a := answerTo(message, 9); change(a); return [][]byte{a} }
	}
	for _, c := range []struct {
		name     string
		f        *btFirmware
		m        Message
		want     error
		requests int
		took     time.Duration // at least, and at most a second more
	}{
		{"an answer", &btFirmware{}, Message{}, nil, 1, 0},
		{"a message taken late", &btFirmware{stalls: 4 * time.Second}, Message{}, nil, 1, 4 * time.Second},
		{"an answer that takes time", &btFirmware{thinks: in(4 * time.Second)}, Message{}, nil, 1, 4 * time.Second},
		{"a message and its answer that both take time", &btFirmware{stalls: 4 * time.Second, thinks: in(4 * time.Second)},
			Message{}, nil, 1, 8 * time.Second},
		{"an answer that takes longer than usual", &btFirmware{thinks: in(9 * time.Second)}, Message{Patience: 10 * time.Second},
			nil, 1, 9 * time.Second},
		{"an answer that is too late", &btFirmware{thinks: in(time.Hour)}, Message{Once: true}, ErrStalled, 1, 5 * time.Second},
		{"an answer that does not come, and the next does", &btFirmware{forgets: 1}, Message{}, nil, 2, 5 * time.Second},
		{"answers that never come", &btFirmware{forgets: 9}, Message{}, ErrStalled, 3, 15 * time.Second},
		{"the answer to a message that timed out", &btFirmware{answers: late}, Message{}, nil, 1, 0},
		{"one that the controller gives before it takes the message", &btFirmware{first: []byte{4, 7 << 2, 0, 1, 0}},
			Message{Once: true}, nil, 1, 0},
		{"an interface that goes off", &btFirmware{quits: true}, Message{Once: true}, ErrUntaken, 1, 5 * time.Second},
		{"an answer that comes after the message is sent again", &btFirmware{thinks: in(7*time.Second, 4*time.Second)},
			Message{}, nil, 2, 9 * time.Second},
		{"a message that is not taken", &btFirmware{deaf: 9}, Message{}, ErrUntaken, 0, 15 * time.Second},
		{"the same, sent once", &btFirmware{deaf: 9}, Message{Once: true}, ErrUntaken, 0, 5 * time.Second},
		{"an interface that is off", &btFirmware{off: true}, Message{}, ErrUntaken, 0, 15 * time.Second},
		{"a controller that is busy", &btFirmware{ctrl: 0x80}, Message{Once: true}, ErrUntaken, 0, 5 * time.Second},
		{"a host that was left busy", &btFirmware{ctrl: 0x40}, Message{}, nil, 1, 0},
		{"an answer that was left unread", &btFirmware{ctrl: 0x08, out: []byte{4, 7 << 2, 1, 1, 0}}, Message{}, nil, 1, 0},
		{"an answer that was left half read", &btFirmware{ctrl: 0x48, out: []byte{4, 7 << 2, 1, 1, 0}, read: 2},
			Message{}, nil, 1, 0},
		{"an event that waits", &btFirmware{ctrl: 0x10}, Message{}, nil, 1, 0},
		{"an answer of another function", &btFirmware{answers: of(func(a []byte) { a[1] = 8 << 2 })}, Message{}, ErrRules, 1, 0},
		{"an answer of another command", &btFirmware{answers: of(func(a []byte) { a[3]++ })}, Message{}, ErrRules, 1, 0},
		{"an answer with no completion code", &btFirmware{answers: of(func(a []byte) { a[0] = 3 })}, Message{}, ErrRules, 1, 0},
		{"an answer with no number", &btFirmware{answers: of(func(a []byte) { a[0] = 1 })}, Message{}, ErrRules, 1, 0},
		{"registers that break", &btFirmware{breaks: 4}, Message{}, errBroken, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				if c.f.answers == nil {
					c.f.answers = repeats
				}
				from, event := time.Now(), c.f.ctrl&0x10
				c.m.Request = raw([]byte{6 << 2, 1, 9}).Request
				got, err := new(BT).over(t.Context(), c.f, c.m)
				took := time.Since(from)
				if !errors.Is(err, c.want) || errors.Is(err, ErrUntaken) != errors.Is(c.want, ErrUntaken) {
					t.Fatalf("Exchange = %v, want %v", err, c.want)
				}
				if err == nil && (got.Completion != 0 || !bytes.Equal(got.Data, []byte{9})) {
					t.Errorf("it is answered by %+v", got)
				}
				if len(c.f.requests) != c.requests {
					t.Errorf("it sent % x, want %d messages", c.f.requests, c.requests)
				}
				for _, r := range c.f.requests {
					if len(r) != 5 || r[0] != 4 || r[1] != 6<<2 || r[3] != 1 || r[4] != 9 {
						t.Errorf("it sent % x", r)
					}
				}
				if took < c.took || took > c.took+time.Second {
					t.Errorf("it took %v, want %v", took, c.took)
				}
				if err == nil && c.f.ctrl != event || c.f.cleared != 0 {
					t.Errorf("the interface is left as %#x, and %d events are cleared", c.f.ctrl, c.f.cleared)
				}
			})
		})
	}
}

// Answers that belong to no message do not hold up the end of the wait for the one that does.
func TestBTStaleAnswersWithoutEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		from := time.Now()
		f := &btFirmware{}
		f.answers = func(message []byte) [][]byte {
			old := answerTo(message)
			old[2]--
			f.after(time.Second, func() { f.waiting = append(f.waiting, f.answers(message)...); f.give() })
			return [][]byte{old}
		}
		_, err := new(BT).over(t.Context(), f, Message{Request: deviceID.Request, Once: true})
		if took := time.Since(from); !errors.Is(err, ErrStalled) || took < 5*time.Second || took > 6*time.Second {
			t.Errorf("Exchange = %v after %v", err, took)
		}
	})
}

// Each message has another number than the one before, also where it is sent again.
func TestBTNumbers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, b := &btFirmware{answers: repeats, forgets: 1}, new(BT)
		for range 300 {
			if _, err := b.over(t.Context(), f, deviceID); err != nil {
				t.Fatal(err)
			}
		}
		if len(f.requests) != 301 {
			t.Fatalf("%d messages were sent", len(f.requests))
		}
		for i, r := range f.requests[1:] {
			if r[2] != f.requests[i][2]+1 {
				t.Fatalf("message %d has the number %d after %d", i+1, r[2], f.requests[i][2])
			}
		}
	})
}

func TestBTLengths(t *testing.T) {
	for n, want := range map[int]error{2: nil, maxBT: nil, maxBT + 1: ErrLength} {
		f := &btFirmware{answers: func(m []byte) [][]byte { return [][]byte{answerTo(m)} }}
		message := slices.Concat([]byte{6 << 2, 1}, bytes.Repeat([]byte{7}, n-2))
		_, err := new(BT).over(t.Context(), f, raw(message))
		if !errors.Is(err, want) {
			t.Errorf("a message of %d bytes gives %v, want %v", n, err, want)
		}
		if err == nil && (len(f.requests[0]) != n+2 || int(f.requests[0][0]) != n+1) {
			t.Errorf("a message of %d bytes is sent as % x", n, f.requests[0])
		}
	}
	longest := bytes.Repeat([]byte{7}, 251)
	f := &btFirmware{answers: func(m []byte) [][]byte { return [][]byte{answerTo(m, longest...)} }}
	if got, err := new(BT).over(t.Context(), f, deviceID); err != nil || !bytes.Equal(got.Data, longest) {
		t.Errorf("the longest answer gives %d bytes of data, %v", len(got.Data), err)
	}
}

// An exchange that is cut off leaves nothing that disturbs the next.
func TestBTCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, b := &btFirmware{answers: repeats, thinks: in(3 * time.Second)}, new(BT)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		_, err := b.over(ctx, f, deviceID)
		if !errors.Is(err, ErrStalled) || errors.Is(err, ErrUntaken) || !errors.Is(err, context.DeadlineExceeded) ||
			len(f.requests) != 1 {
			t.Errorf("Exchange = %v after %d messages", err, len(f.requests))
		}
		if got, err := b.over(t.Context(), f, raw([]byte{6 << 2, 1, 5})); err != nil || !bytes.Equal(got.Data, []byte{5}) {
			t.Errorf("the next is answered by %+v, %v", got, err)
		}
	})
}
