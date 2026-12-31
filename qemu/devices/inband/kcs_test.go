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

const stateFailed = 3 // the error state

// kcsFirmware is the controller's end of a channel, which acts on each byte as the host writes it.
type kcsFirmware struct {
	mu       sync.Mutex
	out      []byte // the answer it gives
	stall    int    // the byte of the host's, counted from 1, that it takes late, 0 for none
	late     time.Duration
	stray    int           // the one that it takes into its error state
	endless  bool          // its answer never ends
	idles    bool          // it takes the start of a write and stays idle
	thinks   time.Duration // before the first byte of its answer
	mulls    time.Duration // before the status that follows an abort
	breaks   int           // the access that ends in errBroken
	state    uint32
	status   uint32
	odr      uint32
	got      []byte
	ending   bool
	sent     int
	writes   int
	accesses int
	codes    []byte
	requests [][]byte
}

var errBroken = errors.New("broken")

func (f *kcsFirmware) access() error {
	if f.accesses++; f.accesses == f.breaks {
		return errBroken
	}
	return nil
}

func (f *kcsFirmware) get(_ context.Context, r register) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r == odr {
		f.status &^= obf
		return f.odr, f.access()
	}
	return f.status | f.state<<stateShift, f.access()
}

func (f *kcsFirmware) set(_ context.Context, r register, v uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r == str {
		f.status = f.status&^uint32(cd) | v
		return f.access()
	}
	command, b := f.status&cd != 0, byte(v)
	f.status |= ibf
	f.writes++
	if command {
		f.codes = append(f.codes, b)
	}
	switch f.writes {
	case f.stall:
		if f.late > 0 {
			f.after(f.late, func() { f.take(command, b) })
		}
	case f.stray:
		f.status &^= ibf
		f.state = stateFailed
	default:
		f.take(command, b)
	}
	return f.access()
}

func (f *kcsFirmware) after(d time.Duration, do func()) {
	time.AfterFunc(d, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		do()
	})
}

func (f *kcsFirmware) say(b byte) { f.odr, f.status = uint32(b), f.status|obf }

func (f *kcsFirmware) take(command bool, b byte) {
	f.status &^= ibf
	switch {
	case command && b == getStatusAbort:
		f.state = stateFailed
		f.say(0)
	case command && b == writeStart:
		f.state, f.got, f.ending = stateWrite, nil, false
		if f.idles {
			f.state = stateIdle
		}
		f.say(0)
	case command:
		f.ending = true
		f.say(0)
	case f.state == stateFailed && b == 0:
		f.state, f.sent = stateRead, len(f.out)
		f.after(f.mulls, func() { f.say(1) })
	case f.state == stateWrite:
		f.got = append(f.got, b)
		if !f.ending {
			f.say(0)
			return
		}
		f.requests = append(f.requests, f.got)
		f.state, f.sent = stateRead, 1
		f.after(f.thinks, func() { f.say(f.out[0]) })
	case f.state == stateRead && f.sent < len(f.out):
		f.say(f.out[f.sent])
		f.sent++
	case f.state == stateRead && f.endless:
		f.say(0)
	case f.state == stateRead:
		f.state = stateIdle
		f.say(0)
	}
}

func TestKCS(t *testing.T) {
	ask, reply := []byte{6 << 2, 1, 9}, []byte{7 << 2, 1, 0, 0x20}
	whole := []byte{writeStart, writeEnd}
	again := slices.Concat([]byte{writeStart, getStatusAbort}, whole)
	for _, c := range []struct {
		name  string
		f     *kcsFirmware
		m     Message
		want  error
		codes []byte
		took  time.Duration // at least, and at most a second more
	}{
		{"an answer", &kcsFirmware{}, Message{}, nil, whole, 0},
		{"a byte left over from before", &kcsFirmware{status: obf}, Message{}, nil, whole, 0},
		{"a byte taken late within its step", &kcsFirmware{stall: 1, late: 4 * time.Second}, Message{}, nil, whole,
			4 * time.Second},
		{"a byte taken after its step", &kcsFirmware{stall: 1, late: 6 * time.Second}, Message{}, nil, again, 6 * time.Second},
		{"the same, sent once", &kcsFirmware{stall: 1, late: 6 * time.Second}, Message{Once: true}, ErrUntaken, whole[:1],
			5 * time.Second},
		{"a byte taken astray", &kcsFirmware{stray: 2}, Message{}, nil, again, 0},
		{"a channel that is in its error state", &kcsFirmware{state: stateFailed}, Message{}, nil,
			append([]byte{getStatusAbort}, whole...), 0},
		{"an abort whose status takes time", &kcsFirmware{state: stateFailed, mulls: 4 * time.Second}, Message{}, nil,
			append([]byte{getStatusAbort}, whole...), 4 * time.Second},
		{"an abort that goes astray at its zero byte", &kcsFirmware{state: stateFailed, stray: 2}, Message{}, nil,
			append([]byte{getStatusAbort, getStatusAbort}, whole...), 0},
		{"an abort that goes astray at the read of its status", &kcsFirmware{state: stateFailed, stray: 3}, Message{}, nil,
			append([]byte{getStatusAbort, getStatusAbort}, whole...), 0},
		{"an answer that takes time", &kcsFirmware{thinks: 4 * time.Second}, Message{}, nil, whole, 4 * time.Second},
		{"an answer that takes longer than a step", &kcsFirmware{thinks: 9 * time.Second}, Message{Patience: 10 * time.Second},
			nil, whole, 9 * time.Second},
		{"an answer that is too late", &kcsFirmware{thinks: time.Hour}, Message{Once: true}, ErrStalled, whole, 5 * time.Second},
		{"a channel that nobody reads", &kcsFirmware{stall: 1}, Message{}, ErrUntaken, []byte{writeStart}, 15 * time.Second},
		{"a byte that is never taken", &kcsFirmware{stall: 3}, Message{}, ErrStalled, whole[:1], 15 * time.Second},
		{"a start that is not taken as one", &kcsFirmware{idles: true}, Message{}, ErrRules,
			[]byte{writeStart, getStatusAbort, writeStart, getStatusAbort, writeStart}, 0},
		{"a channel that a message left in the middle, and a message sent once", &kcsFirmware{state: stateRead},
			Message{Once: true}, nil, append([]byte{getStatusAbort}, whole...), 0},
		{"a byte taken astray, and a message sent once", &kcsFirmware{stray: 2}, Message{Once: true}, ErrRules, whole[:1], 0},
		{"a start taken astray, and a message sent once", &kcsFirmware{stray: 1}, Message{Once: true}, ErrRules, whole[:1], 0},
		{"registers that break", &kcsFirmware{breaks: 9}, Message{}, errBroken, whole[:1], 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c.f.out = reply
				from := time.Now()
				c.m.Request = raw(ask).Request
				got, err := new(KCS).over(t.Context(), c.f, c.m)
				took := time.Since(from)
				if !errors.Is(err, c.want) || errors.Is(err, ErrUntaken) != errors.Is(c.want, ErrUntaken) {
					t.Fatalf("Exchange = %v, want %v", err, c.want)
				}
				if err == nil && (got.Completion != 0 || !bytes.Equal(got.Data, reply[3:]) ||
					!bytes.Equal(c.f.requests[len(c.f.requests)-1], ask)) {
					t.Errorf("it asked % x and answered %+v", c.f.requests, got)
				}
				if !bytes.Equal(c.f.codes, c.codes) {
					t.Errorf("the control codes were % x, want % x", c.f.codes, c.codes)
				}
				if took < c.took || took > c.took+time.Second {
					t.Errorf("it took %v, want %v", took, c.took)
				}
				if err != nil {
					return
				}
				if s, _ := c.f.get(t.Context(), str); stateOf(s) != stateIdle || s&(ibf|obf) != 0 {
					t.Errorf("the channel is left as %#x", s)
				}
			})
		})
	}
}

func TestKCSLengths(t *testing.T) {
	answer := func(n int) *kcsFirmware { return &kcsFirmware{out: append([]byte{1 << 2, 0}, make([]byte, n-2)...)} }
	for n, want := range map[int]error{2: nil, maxKCS: nil, maxKCS + 1: ErrLength} {
		if _, err := new(KCS).over(t.Context(), answer(3), raw(make([]byte, n))); !errors.Is(err, want) {
			t.Errorf("a message of %d bytes gives %v, want %v", n, err, want)
		}
	}
	f := answer(maxKCS + 1)
	if _, err := new(KCS).over(t.Context(), f, deviceID); !errors.Is(err, ErrRules) || f.state != stateIdle {
		t.Errorf("an answer that is too long gives %v, and leaves the channel in state %d", err, f.state)
	}
	if got, err := new(KCS).over(t.Context(), answer(maxKCS), raw(make([]byte, 2))); err != nil || len(got.Data) != maxKCS-3 {
		t.Errorf("the longest answer gives %d bytes of data, %v", len(got.Data), err)
	}
}

// An answer that never ends is given up, and the message is not sent again. The next message has the channel to itself.
func TestKCSAnswerWithoutEnd(t *testing.T) {
	out := []byte{7 << 2, 1, 0}
	f := &kcsFirmware{out: out, endless: true, breaks: 1 << 16}
	if _, err := new(KCS).over(t.Context(), f, deviceID); !errors.Is(err, ErrRules) || len(f.requests) != 1 {
		t.Errorf("Exchange = %v after %d messages, want ErrRules after 1", err, len(f.requests))
	}
	f.endless = false
	if got, err := new(KCS).over(t.Context(), f, deviceID); err != nil || got.Completion != 0 || len(got.Data) != 0 {
		t.Errorf("the next message is answered by %+v, %v", got, err)
	}
}

// What the controller sends is given to the caller only if it answers the message, and the message is not sent again.
func TestKCSAnswerToAnother(t *testing.T) {
	for name, out := range map[string][]byte{"of another function": {8 << 2, 1, 0}, "of another command": {7 << 2, 2, 0},
		"without a completion code": {7 << 2, 1}} {
		f := &kcsFirmware{out: out}
		if got, err := new(KCS).over(t.Context(), f, deviceID); !errors.Is(err, ErrRules) || len(f.requests) != 1 {
			t.Errorf("an answer %s gives %+v, %v after %d messages", name, got, err, len(f.requests))
		}
	}
}

func TestKCSCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		f := &kcsFirmware{stall: 2}
		_, err := new(KCS).over(ctx, f, raw(make([]byte, 2)))
		if !errors.Is(err, ErrStalled) || !errors.Is(err, context.DeadlineExceeded) || f.writes != 2 {
			t.Errorf("Exchange = %v after %d bytes, want no more than the 2 before its end", err, f.writes)
		}
	})
}

// early notes whether the start of a message finds the output register full.
type early struct {
	*kcsFirmware
	full bool
}

func (e *early) set(ctx context.Context, r register, v uint32) error {
	e.full = e.full || r == idr && v == writeStart && e.status&obf != 0
	return e.kcsFirmware.set(ctx, r, v)
}

// A byte that an earlier message left is read before the next one starts. Later it could be the controller's answer to the start.
func TestKCSReadsWhatIsLeftFirst(t *testing.T) {
	e := &early{kcsFirmware: &kcsFirmware{status: obf, out: []byte{7 << 2, 1, 0}}}
	if _, err := new(KCS).over(t.Context(), e, deviceID); err != nil || e.full {
		t.Errorf("Exchange = %v, and the message starts with a byte unread: %t", err, e.full)
	}
}
