// SPDX-License-Identifier: BSD-3-Clause

package crash

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The texts are what debug.SetCrashOutput got of a small program, run once for each way to end, built by Go 1.27.
func read(t testing.TB, name string) []byte {
	b, err := os.ReadFile(filepath.Join("testdata", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const nilPointerLine = "panic: runtime error: invalid memory address or nil pointer dereference"

var lamp = "example.com/house/lamp.v2"

func inMain(function string, line int) Frame { return Frame{"main", function, "main.go", line} }

func TestParse(t *testing.T) {
	for name, want := range map[string]Crash{
		"error":      {"panic: the lamp in the hall is gone", Panic, []Frame{inMain("main", 28)}},
		"struct":     {"panic: (main.room) 0x48ee98", Panic, []Frame{inMain("main", 30)}},
		"nilpointer": {nilPointerLine, NilPointer, []Frame{inMain("main", 33)}},
		"nilmap":     {"panic: assignment to entry in nil map", NilMap, []Frame{inMain("main", 35)}},
		"index":      {"panic: runtime error: index out of range [7] with length 1", Index, []Frame{inMain("main", 38)}},
		"slice":      {"panic: runtime error: slice bounds out of range [7:1]", Slice, []Frame{inMain("main", 41)}},
		"divide":     {"panic: runtime error: integer divide by zero", Divide, []Frame{inMain("main", 43)}},
		"assert":     {"panic: interface conversion: interface {} is string, not int", Assertion, []Frame{inMain("main", 46)}},
		"closed":     {"panic: close of closed channel", Closed, []Frame{inMain("main", 50)}},
		"makeslice":  {"panic: runtime error: makeslice: len out of range", MakeSlice, []Frame{inMain("main", 52)}},
		"method": {nilPointerLine, NilPointer,
			[]Frame{{lamp, "(*Lamp).Light", "l.go", 6}, inMain("main.func1", 65)}},
		"generic": {"panic: generic", Panic,
			[]Frame{inMain("main.func2", 68), {lamp, "Map[...]", "l.go", 11}, inMain("main", 68)}},
		"deadlock": {"", FatalError, []Frame{
			{"internal/sync", "runtime_SemacquireMutex", "sema.go", 95},
			{"internal/sync", "(*Mutex).lockSlow", "mutex.go", 149},
			{"internal/sync", "(*Mutex).Lock", "mutex.go", 70},
			{"sync", "(*Mutex).Lock", "mutex.go", 46},
			inMain("main", 56)}},
		"concurrent": {"", FatalError, []Frame{{"internal/runtime/maps", "fatal", "panic.go", 1197}, inMain("main.func3", 74)}},
	} {
		got := Parse(read(t, name))
		if got.First != want.First || got.Kind != want.Kind || !slices.Equal(got.Frames, want.Frames) {
			t.Errorf("%s is read as %q %q %+v", name, got.First, got.Kind, got.Frames)
		}
	}
}

// The stack of the runtime that comes before the goroutine's own is not the one that crashed.
func TestParseLong(t *testing.T) {
	overflow := Parse(read(t, "overflow"))
	if overflow.First != "" || overflow.Kind != FatalError || len(overflow.Frames) != MaxFrames ||
		overflow.Frames[0] != (Frame{"main", "deep", "main.go", 20}) {
		t.Errorf("overflow is read as %q %q, %d frames, first %+v", overflow.First, overflow.Kind, len(overflow.Frames),
			overflow.Frames[:1])
	}
	quit := Parse(read(t, "quit"))
	if quit.First != "SIGQUIT: quit" || quit.Kind != Quit ||
		!slices.Contains(quit.Frames, Frame{"main", "main", "main.go", 61}) ||
		quit.Frames[0] != (Frame{"internal/runtime/syscall/linux", "Syscall6", "asm_linux_amd64.s", 36}) {
		t.Errorf("quit is read as %q %q %+v", quit.First, quit.Kind, quit.Frames)
	}
}

// A text that the end of a pipe has cut gives what is whole in it, and no line number that is cut.
func TestParseCut(t *testing.T) {
	text := string(read(t, "generic"))
	at := strings.Index(text, "l.go:11") + len("l.go:1")
	got := Parse([]byte(text[:at]))
	if want := []Frame{inMain("main.func2", 68)}; got.First != "panic: generic" || !slices.Equal(got.Frames, want) {
		t.Errorf("the cut text is read as %q %+v", got.First, got.Frames)
	}
	if got := Parse([]byte("panic: gener")); got.First != "panic: gener" || got.Kind != Panic || got.Frames != nil {
		t.Errorf("a cut first line is read as %+v", got)
	}
}

// Only the words of Go's runtime name a kind, not a panic's own text that has them further on.
func TestKind(t *testing.T) {
	for first, want := range map[string]Kind{
		"panic: the assignment to entry in nil map failed":     Panic,
		"panic: send on closed channel":                        Closed,
		"panic: close of nil channel":                          Panic,
		"SIGABRT: abort":                                       Quit,
		"SIGSEGV: segmentation violation":                      FatalError,
		"fatal error: all goroutines are asleep - deadlock!":   FatalError,
		"panic: runtime error: slice of length 1 is too short": Panic,
	} {
		if got := Parse([]byte(first + "\n")); got.Kind != want {
			t.Errorf("%q is %q, want %q", first, got.Kind, want)
		}
	}
}

func FuzzParse(f *testing.F) {
	files, err := filepath.Glob("testdata/*.txt")
	if err != nil || len(files) == 0 {
		f.Fatal("no texts", err)
	}
	for _, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Add([]byte("goroutine 1 [running]:\n()\n\t:1\n(\n\t/a/:2 +0x\n"))
	f.Add([]byte("goroutine 1 [running]:\n0000()\n\t/:0\n/a/b()\n\tc.go:1\n"))
	f.Fuzz(func(t *testing.T, text []byte) {
		got := Parse(text)
		if len(got.Frames) > MaxFrames || strings.Contains(got.First, "\n") {
			t.Fatalf("%d frames, first line %q", len(got.Frames), got.First)
		}
		for _, frame := range got.Frames {
			if strings.Contains(frame.File, "/") || strings.Contains(frame.Function, "/") {
				t.Fatalf("a frame has a directory: %+v", frame)
			}
		}
	})
}
