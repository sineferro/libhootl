// SPDX-License-Identifier: BSD-3-Clause

package driven

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/clock"
)

type step struct {
	Number uint64
	Acts   map[string]int
}

func TestSteps(t *testing.T) {
	errNo := errors.New("no such act")
	var s Steps[string]
	done := 0
	for number, fits := range map[uint64]bool{0: false, 1: true, 2: false} {
		if s.Fits(number) != fits {
			t.Errorf("at first %d fits: %t", number, !fits)
		}
	}
	send := func(number uint64, acts map[string]int, err error) (string, error) {
		return s.Do(number, step{number, acts}, func() (string, error) {
			if err != nil {
				return "half", err
			}
			done++
			return string(rune('a' + done - 1)), nil
		})
	}
	one, two := map[string]int{"x": 1, "y": 2, "z": 3}, map[string]int{"x": 2}
	for _, x := range []struct {
		name   string
		number uint64
		acts   map[string]int
		fails  error
		answer string
		err    error
		done   int
	}{
		{"0 is no number", 0, one, nil, "", WrongNumber{1}, 0},
		{"a gap at the start", 2, one, nil, "", WrongNumber{1}, 0},
		{"one that fails", 1, two, errNo, "", errNo, 0},
		{"its number is free again", 1, one, nil, "a", nil, 1},
		{"the last again", 1, one, nil, "a", nil, 1},
		{"and again", 1, one, nil, "a", nil, 1},
		{"the last with another body", 1, two, nil, "", WrongNumber{2}, 1},
		{"a gap", 3, two, nil, "", WrongNumber{2}, 1},
		{"the next that fails", 2, one, errNo, "", errNo, 1},
		{"the last again after that", 1, one, nil, "a", nil, 1},
		{"the next with the body of the last", 2, one, nil, "b", nil, 2},
		{"one that has passed", 1, one, nil, "", WrongNumber{3}, 2},
	} {
		answer, err := send(x.number, x.acts, x.fails)
		if answer != x.answer || err != x.err || done != x.done { //nolint:errorlint // they are values
			t.Errorf("%s: %q, %v, %d done; want %q, %v, %d", x.name, answer, err, done, x.answer, x.err, x.done)
		}
	}
	if s.Last() != 2 || s.Fits(1) || !s.Fits(2) || !s.Fits(3) || s.Fits(4) {
		t.Errorf("the last is %d, or others than it and the next fit", s.Last())
	}
}

func TestABodyWithNoJSON(t *testing.T) {
	var s Steps[int]
	_, err := s.Do(1, math.NaN(), func() (int, error) { t.Error("it was done"); return 0, nil })
	if err == nil || s.Last() != 0 {
		t.Errorf("%v, and the last is %d", err, s.Last())
	}
}

func TestParent(t *testing.T) {
	clk := clock.NewDriven(time.Unix(0, 0))
	p, never := NewParent(clk, time.Minute), NewParent(clk, 0)
	for _, from := range []string{"the start", "a message"} {
		clk.Advance(time.Minute - 1)
		if p.Silent() {
			t.Error("too early after", from)
		}
		clk.Advance(1)
		if !p.Silent() {
			t.Error("not a minute after", from)
		}
		p.Hear()
	}
	if p.Silent() {
		t.Error("it was heard")
	}
	if clk.Advance(time.Hour); never.Silent() {
		t.Error("without a time it is never silent")
	}
}

// A parent that waits for an answer is not missed, however long that takes.
func TestAParentThatWaits(t *testing.T) {
	clk := clock.NewDriven(time.Unix(0, 0))
	p := NewParent(clk, time.Minute)
	first, second := p.Call(), p.Call()
	first()
	clk.Advance(time.Hour)
	if p.Silent() {
		t.Error("it is silent while its call is done")
	}
	second()
	clk.Advance(time.Minute - 1)
	if p.Silent() {
		t.Error("too early after the answer")
	}
	if clk.Advance(1); !p.Silent() {
		t.Error("not a minute after the answer")
	}
}

func TestFollowAParent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		p := NewParent(clock.Real(), time.Minute)
		var mu sync.Mutex // as a sleep puts nothing in order
		var told []bool
		tell := func(silent bool) {
			mu.Lock()
			defer mu.Unlock()
			told = append(told, silent)
		}
		over := make(chan struct{})
		go func() { defer close(over); p.Follow(ctx, tell) }()
		expect := func(what string, after time.Duration, want ...bool) {
			t.Helper()
			time.Sleep(after)
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(told, want) {
				t.Errorf("%s: told %v, want %v", what, told, want)
			}
		}
		expect("just before", time.Minute-1)
		p.Hear()
		expect("heard", time.Minute-1)
		expect("missed", 1, true)
		expect("still", time.Hour, true)
		done := p.Call()
		expect("back", 0, true, false)
		expect("its call goes on", time.Hour, true, false)
		done()
		expect("just before again", time.Minute-1, true, false)
		expect("missed again", time.Minute, true, false, true)
		cancel()
		<-over
		ctx, cancel = context.WithCancel(t.Context())
		never := make(chan struct{})
		go func() { defer close(never); NewParent(clock.Real(), 0).Follow(ctx, func(bool) { t.Error("told") }) }()
		time.Sleep(time.Hour)
		cancel()
		<-never
	})
}
