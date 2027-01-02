// SPDX-License-Identifier: BSD-3-Clause

// Package crash reads the text that Go's runtime writes when it ends a program: the words of a panic, what kind of crash it is,
// and the stack of the goroutine that it begins with. The text is the one that runtime/debug.SetCrashOutput gets.
//
// For a fatal error of the runtime, such as a deadlock, that text has the stacks and not the words: Go writes those to stderr
// alone.
package crash

import (
	"bytes"
	"path"
	"strconv"
	"strings"
)

// MaxFrames is the most frames that Parse gives.
const MaxFrames = 64

// Kind is what a crash is, in one of a few words. It has none of the numbers and names of the crash text.
type Kind string

// The kinds of a crash.
const (
	Panic      Kind = "panic" // a panic that is none of those below
	NilPointer Kind = "nil pointer"
	Index      Kind = "index out of range"
	Slice      Kind = "slice bounds"
	NilMap     Kind = "nil map"
	Divide     Kind = "divide by zero"
	Assertion  Kind = "type assertion"
	Closed     Kind = "closed channel"
	MakeSlice  Kind = "makeslice"
	FatalError Kind = "fatal error" // of the runtime
	Quit       Kind = "quit"        // by SIGQUIT or SIGABRT
)

// runtimeSays has how the runtime begins the words of the panics that have a kind of their own.
var runtimeSays = []struct {
	begins string
	kind   Kind
}{
	{"runtime error: invalid memory address or nil pointer dereference", NilPointer},
	{"runtime error: index out of range", Index},
	{"runtime error: slice bounds out of range", Slice},
	{"assignment to entry in nil map", NilMap},
	{"runtime error: integer divide by zero", Divide},
	{"interface conversion: ", Assertion},
	{"send on closed channel", Closed},
	{"close of closed channel", Closed},
	{"runtime error: makeslice: ", MakeSlice},
}

// Crash is what a crash text says.
type Crash struct {
	// First is the line that says what happened, such as "panic: ..." or "SIGQUIT: quit". It is "" if the text has none. It may
	// have values of the program in it.
	First  string
	Kind   Kind
	Frames []Frame // of the first goroutine, the innermost first, MaxFrames at most
}

// Frame is one function of a stack. It has no arguments, and of the file no directory.
type Frame struct {
	Package  string // the import path, "" for a builtin such as panic
	Function string // without the package, such as (*Core).post
	File     string
	Line     int
}

// Parse reads a crash text. It may be cut anywhere: a line that is not whole is left out, but for the first.
func Parse(text []byte) Crash {
	lines := strings.Split(string(bytes.TrimLeft(text, "\n")), "\n")
	var c Crash
	if first := lines[0]; first != "" && !strings.HasPrefix(first, "goroutine ") && !strings.HasPrefix(first, "runtime") {
		c.First = first
	}
	c.Kind = kindOf(c.First)
	lines = lines[:len(lines)-1] // what follows the last end of a line is cut, or nothing
	in := false
	for i := 0; i+1 < len(lines) && len(c.Frames) < MaxFrames; i++ {
		line := lines[i]
		switch {
		case !in:
			in = strings.HasPrefix(line, "goroutine ") && strings.HasSuffix(line, ":")
		case line == "" || strings.HasPrefix(line, "created by "):
			return c
		default:
			if frame, ok := frameOf(line, lines[i+1]); ok {
				c.Frames = append(c.Frames, frame)
				i++
			}
		}
	}
	return c
}

func kindOf(first string) Kind {
	if says, is := strings.CutPrefix(first, "panic: "); is {
		for _, r := range runtimeSays {
			if strings.HasPrefix(says, r.begins) {
				return r.kind
			}
		}
		return Panic
	}
	if strings.HasPrefix(first, "SIGQUIT: ") || strings.HasPrefix(first, "SIGABRT: ") {
		return Quit
	}
	return FatalError
}

// frameOf reads the two lines of a function: its name with the arguments, and behind a tab the file and the line.
func frameOf(function, at string) (Frame, bool) {
	args := strings.LastIndexByte(function, '(')
	at, indented := strings.CutPrefix(at, "\t")
	if args <= 0 || !strings.HasSuffix(function, ")") || !indented {
		return Frame{}, false
	}
	for _, register := range []string{" fp=", " +0x"} {
		if i := strings.LastIndex(at, register); i >= 0 {
			at = at[:i]
		}
	}
	colon := strings.LastIndexByte(at, ':')
	if colon < 0 {
		return Frame{}, false
	}
	line, err := strconv.ParseUint(at[colon+1:], 10, 31)
	if err != nil {
		return Frame{}, false
	}
	frame := Frame{Function: function[:args], File: path.Base(at[:colon]), Line: int(line)}
	// The package ends at the first dot after the last slash of the path. Type parameters have slashes of their own.
	head, _, _ := strings.Cut(frame.Function, "[")
	head, _, _ = strings.Cut(head, "(")
	slash := strings.LastIndexByte(head, '/') + 1
	if dot := strings.IndexByte(head[slash:], '.'); dot >= 0 {
		dot += slash
		// The linker writes a dot of the last element of a path as %2e.
		frame.Package = strings.ReplaceAll(frame.Function[:dot], "%2e", ".")
		frame.Function = frame.Function[dot+1:]
	}
	// A text that is not Go's may have a path anywhere.
	return frame, frame.File != "/" && !strings.Contains(frame.Function, "/")
}
