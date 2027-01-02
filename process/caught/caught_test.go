// SPDX-License-Identifier: BSD-3-Clause

package caught_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/process/caught"
	"github.com/sineferro/libhootl/process/crash"
)

// of runs f, which panics, and tells of the panic as a program does that survives it.
func of(f func()) {
	defer func() { caught.Panic(recover()) }()
	f()
}

func collect(t *testing.T) *[]caught.Caught {
	var got []caught.Caught
	caught.Tell(func(c caught.Caught) { got = append(got, c) })
	t.Cleanup(func() { caught.Tell(nil) })
	return &got
}

var (
	none  []int
	table map[int]int
)

func index()     { _ = none[len(none)+1] }
func pointer()   { var p *struct{ a int }; p.a = 1 }
func words()     { panic("canary") }
func another()   { panic(errors.New("canary")) }
func closing()   { c := make(chan int); close(c); close(c) }
func nilMap()    { table[0] = 1 }
func assertion() { var v any = 1; _ = v.(string) }

// Of a panic its kind and its stack are told, beginning where it was raised, and nothing of its value.
func TestPanic(t *testing.T) {
	for name, c := range map[string]struct {
		f    func()
		kind crash.Kind
	}{
		"index": {index, crash.Index}, "pointer": {pointer, crash.NilPointer}, "words": {words, crash.Panic},
		"another": {another, crash.Panic}, "closing": {closing, crash.Closed}, "nilMap": {nilMap, crash.NilMap},
		"assertion": {assertion, crash.Assertion},
	} {
		got := collect(t)
		of(c.f)
		if len(*got) != 1 || (*got)[0].Kind != c.kind {
			t.Errorf("%s: told %+v, want one %s", name, *got, c.kind)
			continue
		}
		frames := (*got)[0].Frames
		culprit, _ := crash.Culprit(frames)
		if culprit.Function != name || culprit.File != "caught_test.go" || culprit.Line == 0 {
			t.Errorf("%s: the panic is of %+v in %+v", name, culprit, frames)
		}
		for _, f := range frames {
			if strings.HasSuffix(f.Package, "/process/caught") || f.Function == "Stack" {
				t.Errorf("%s: the stack has the telling itself: %+v", name, f)
			}
		}
	}
}

func TestNothing(t *testing.T) {
	got := collect(t)
	of(func() {})
	if len(*got) != 0 {
		t.Errorf("no panic, and told %+v", *got)
	}
	caught.Tell(nil)
	of(words)
	if len(*got) != 0 {
		t.Errorf("nobody asked, and told %+v", *got)
	}
}

// One of each kind and function is told in a run, and 16 in all.
func TestLimits(t *testing.T) {
	got := collect(t)
	of(words)
	of(words)
	of(another)
	if len(*got) != 2 {
		t.Fatalf("told %d, want 2", len(*got))
	}
	of(func() { words() })
	if len(*got) != 2 {
		t.Errorf("another caller of the same function is told: %+v", *got)
	}
	for _, f := range []func(){
		func() { panic(1) }, func() { panic(2) }, func() { panic(3) }, func() { panic(4) }, func() { panic(5) },
		func() { panic(6) }, func() { panic(7) }, func() { panic(8) }, func() { panic(9) }, func() { panic(10) },
		func() { panic(11) }, func() { panic(12) }, func() { panic(13) }, func() { panic(14) }, func() { panic(15) },
	} {
		of(f)
	}
	if len(*got) != 16 {
		t.Errorf("17 of them give %d", len(*got))
	}
	// A new telling counts anew.
	got = collect(t)
	of(words)
	if len(*got) != 1 {
		t.Errorf("after Tell, told %d", len(*got))
	}
}

// Off, which is the default, it costs no allocation.
func TestOff(t *testing.T) {
	value := any("x")
	if n := testing.AllocsPerRun(100, func() { caught.Panic(value) }); n != 0 {
		t.Errorf("%v allocations", n)
	}
}
