// SPDX-License-Identifier: BSD-3-Clause

package reread

import (
	"errors"
	"slices"
	"testing"
)

func TestValue(t *testing.T) {
	is, fails := 1, error(nil)
	read := func() (int, error) { return is, fails }
	var told []string
	v, err := New(read, func(err error) { told = append(told, err.Error()) })
	if err != nil {
		t.Fatal(err)
	}
	step := func(next int, err error, want, lines int) {
		t.Helper()
		is, fails = next, err
		if got := v.Now(); got != want || len(told) != lines {
			t.Errorf("it is %d and told %q, want %d and %d lines", got, told, want, lines)
		}
	}
	step(2, nil, 2, 0)
	step(3, errors.New("a"), 2, 1)
	step(3, errors.New("a"), 2, 1)
	step(3, errors.New("b"), 2, 2)
	step(4, nil, 4, 2)
	step(5, errors.New("b"), 4, 3)
	if _, err := New(read, nil); err == nil {
		t.Error("what is wrong at the start is kept")
	}
	is, fails = 6, nil
	quiet, err := New(read, nil)
	if err != nil {
		t.Fatal(err)
	}
	fails = errors.New("c")
	if got := quiet.Now(); got != 6 {
		t.Errorf("with nobody to tell, it is %d, want 6", got)
	}
}

func TestToldMayAskForTheValue(t *testing.T) {
	fails := error(nil)
	var v *Value[int]
	var told []string
	v, err := New(func() (int, error) { return 1, fails }, func(err error) {
		if v.Now() != 1 {
			t.Error("the last good value is gone")
		}
		told = append(told, err.Error())
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, next := range []string{"a", "b"} {
		fails = errors.New(next)
		if got := v.Now(); got != 1 {
			t.Errorf("it is %d, want 1", got)
		}
	}
	if !slices.Equal(told, []string{"a", "b"}) {
		t.Errorf("it told %q", told)
	}
}

// While told is busy with one error, others go on. Told gets the newest of their errors afterwards, and never two at once.
func TestToldIsSlow(t *testing.T) {
	fails := error(nil)
	busy, free := make(chan struct{}), make(chan struct{})
	var told []string
	v, err := New(func() (int, error) { return 1, fails }, func(err error) {
		if told = append(told, err.Error()); len(told) == 1 {
			close(busy)
			<-free
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	fails = errors.New("a")
	done := make(chan int)
	go func() { done <- v.Now() }()
	<-busy
	for _, next := range []string{"b", "c"} {
		fails = errors.New(next)
		if got := v.Now(); got != 1 {
			t.Errorf("it is %d, want 1", got)
		}
	}
	close(free)
	<-done
	v.Now()
	v.Now()
	if !slices.Equal(told, []string{"a", "c"}) {
		t.Errorf("it told %q", told)
	}
}

func TestToldPanics(t *testing.T) {
	fails, count := error(nil), 0
	v, err := New(func() (int, error) { return 1, fails }, func(error) {
		if count++; count == 1 {
			panic("broken")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	fails = errors.New("a")
	func() {
		defer func() { _ = recover() }()
		v.Now()
	}()
	fails = errors.New("b")
	if got := v.Now(); got != 1 || count != 2 {
		t.Errorf("it is %d and told %d times, want 1 and 2", got, count)
	}
}
