// SPDX-License-Identifier: BSD-3-Clause

// Package sentry tells a Sentry of one error of a program, and sends what Event holds and nothing else: no words of the error,
// no name of the computer, no user, no directory. It alone imports Sentry's library, which by itself would add such things.
package sentry

import (
	"cmp"
	"context"
	"net/http"
	"path"
	"runtime"
	"slices"
	"strconv"
	"time"

	library "github.com/getsentry/sentry-go"

	"github.com/sineferro/libhootl/process/crash"
)

// TestFailed is the kind of a test that failed, which is told by its names in place of a stack.
const TestFailed crash.Kind = "test failed"

// Event is all that is told of an error.
type Event struct {
	Program, Version string
	Environment      string // "" for "program"
	At               time.Time
	Kind             crash.Kind
	Frames           []crash.Frame // of the error, the innermost first, none if there is no stack
	Recovered        bool          // the program lives on

	// Of the kind TestFailed:
	Package, Test string // Test is "" for a package that failed without a test of it
	More          int    // in place of both: how many tests failed beside those that are told
}

// Send tells the Sentry of dsn of e, and does nothing for an empty dsn. It asks once, follows no redirect, and gives up when
// ctx is done. A proxy is taken from the environment. It fails only for a dsn that is wrong: nobody is told of an answer.
//
// The request has the time at which it is sent in the local time, which says where the computer is. A sender to whom that
// matters sets time.Local.
func Send(ctx context.Context, dsn string, e Event) error {
	// The library would read SENTRY_DSN, and it reads the other variables for what is left empty.
	if dsn == "" {
		return nil
	}
	e.Environment = cmp.Or(e.Environment, "program")
	client, err := library.NewClient(library.ClientOptions{
		Dsn:                  dsn,
		Release:              e.Program + "@" + e.Version,
		Environment:          e.Environment,
		Integrations:         func([]library.Integration) []library.Integration { return nil },
		BeforeSend:           anew,
		DisableClientReports: true,
		Transport:            bounded{library.NewHTTPSyncTransport(), ctx},
		HTTPClient: &http.Client{
			Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DisableCompression: true, DisableKeepAlives: true,
				ForceAttemptHTTP2: true},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	})
	if err != nil {
		return err
	}
	defer client.Close()
	// The library gets an empty event: anew makes what is sent.
	client.CaptureEvent(&library.Event{}, &library.EventHint{Data: e}, nil)
	return nil
}

// bounded sends within a context, which the library's interface has no place for.
type bounded struct {
	*library.HTTPSyncTransport
	ctx context.Context //nolint:containedctx // it lives as long as one Send
}

func (b bounded) SendEvent(e *library.Event) { b.SendEventWithContext(b.ctx, e) }

// anew makes the event that is sent. Of the one of the library, which has what it found out about the computer, only the random
// ID and the name of the library are taken.
func anew(from *library.Event, hint *library.EventHint) *library.Event {
	e, ok := hint.Data.(Event)
	if !ok {
		return nil
	}
	level := library.LevelFatal
	if e.Recovered {
		level = library.LevelError
	}
	handled := e.Recovered
	exception := library.Exception{Type: string(e.Kind), Mechanism: &library.Mechanism{Type: "generic", Handled: &handled}}
	// The fingerprint has no program, so that a crash in a package that programs share is one issue.
	fingerprint := []string{string(e.Kind), e.Program}
	if e.Kind == TestFailed {
		level, handled = library.LevelError, true
		exception.Module, exception.Value = e.Package, cmp.Or(e.Test, "(the package)")
		fingerprint = []string{string(e.Kind), e.Package, e.Test}
		if e.More > 0 {
			exception.Value, fingerprint = strconv.Itoa(e.More)+" more", []string{string(e.Kind), "more"}
		}
	} else if at, is := crash.Culprit(e.Frames); is {
		fingerprint[1] = name(at.Package, at.Function)
		exception.Value = at.Function
		if at.Package != "" {
			exception.Value = path.Base(at.Package) + "." + at.Function
		}
		exception.Stacktrace = &library.Stacktrace{}
		for _, f := range slices.Backward(e.Frames[:min(len(e.Frames), crash.MaxFrames)]) { // Sentry has the oldest call first
			file := f.File
			if f.Package != "" {
				file = f.Package + "/" + file
			}
			exception.Stacktrace.Frames = append(exception.Stacktrace.Frames, library.Frame{Function: f.Function,
				Module: f.Package, Filename: file, Lineno: f.Line, InApp: !f.OfGo()})
		}
	}
	return &library.Event{
		EventID:     from.EventID,
		Sdk:         library.SdkInfo{Name: from.Sdk.Name, Version: from.Sdk.Version},
		Timestamp:   e.At.UTC(),
		Platform:    "go",
		Level:       level,
		Release:     e.Program + "@" + e.Version,
		Environment: e.Environment,
		Tags: map[string]string{"program": e.Program, "goos": runtime.GOOS, "goarch": runtime.GOARCH,
			"go": runtime.Version()},
		Exception:   []library.Exception{exception},
		Fingerprint: fingerprint,
	}
}

func name(pkg, function string) string {
	if pkg == "" {
		return function
	}
	return pkg + "." + function
}
