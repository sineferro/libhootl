// SPDX-License-Identifier: BSD-3-Clause

package sentry_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/net/sentry"
	"github.com/sineferro/libhootl/net/sentry/sentrytest"
	"github.com/sineferro/libhootl/process/crash"
)

var at = time.Date(2030, 1, 2, 3, 4, 5, 0, time.FixedZone("elsewhere", 7200))

// The sender of these tests is one who has set its time to UTC, as Send asks.
func TestMain(m *testing.M) {
	time.Local = time.UTC
	m.Run()
}

func got(t *testing.T, s *sentrytest.Server) sentrytest.Request {
	t.Helper()
	select {
	case r := <-s.Got:
		return r
	default:
		t.Fatal("nothing was sent")
		return sentrytest.Request{}
	}
}

func frames() []crash.Frame {
	return []crash.Frame{
		{Function: "panic", File: "panic.go", Line: 1},
		{Package: "github.com/a/b/machine", Function: "(*Core).post", File: "host.go", Line: 2},
		{Package: "main", Function: "main", File: "main.go", Line: 3},
	}
}

const tags = `"tags":{"go":"GO","goarch":"GOARCH","goos":"GOOS","program":"lamp"}`

func TestSend(t *testing.T) {
	const handled = `"mechanism":{"type":"generic","handled":true,"exception_id":0}`
	failed := func(fingerprint string) string {
		return `{"environment":"test","event_id":"ID","fingerprint":["test failed",` + fingerprint + `],"level":"error",` +
			`"platform":"go","release":"lamp@v1","sdk":{"name":"sentry.go","version":"SDK"},` + tags + `,` +
			`"timestamp":"2030-01-02T01:04:05Z","user":{},"exception":[{"type":"test failed",`
	}
	for name, c := range map[string]struct {
		event sentry.Event
		want  string
	}{
		"crash": {
			sentry.Event{Environment: "lab", Kind: crash.NilPointer, Frames: frames()},
			`{"environment":"lab","event_id":"ID","fingerprint":["nil pointer","github.com/a/b/machine.(*Core).post"],` +
				`"level":"fatal","platform":"go","release":"lamp@v1","sdk":{"name":"sentry.go","version":"SDK"},` + tags + `,` +
				`"timestamp":"2030-01-02T01:04:05Z","user":{},"exception":[{"type":"nil pointer",` +
				`"value":"machine.(*Core).post",` +
				`"stacktrace":{"frames":[` +
				`{"function":"main","module":"main","filename":"main/main.go","lineno":3,"in_app":true},` +
				`{"function":"(*Core).post","module":"github.com/a/b/machine","filename":"github.com/a/b/machine/host.go",` +
				`"lineno":2,"in_app":true},{"function":"panic","filename":"panic.go","lineno":1,"in_app":false}]},` +
				`"mechanism":{"type":"generic","handled":false,"exception_id":0}}]}`,
		},
		// Without a stack the program tells apart, and a recovered panic is an error and no end.
		"bare": {
			sentry.Event{Kind: "internal error", Recovered: true},
			`{"environment":"program","event_id":"ID","fingerprint":["internal error","lamp"],"level":"error",` +
				`"platform":"go","release":"lamp@v1","sdk":{"name":"sentry.go","version":"SDK"},` + tags + `,` +
				`"timestamp":"2030-01-02T01:04:05Z","user":{},"exception":[{"type":"internal error",` +
				`"mechanism":{"type":"generic","handled":true,"exception_id":0}}]}`,
		},
		// A failed test is told by its package and name, and its issue is its own.
		"test": {
			sentry.Event{Environment: "test", Kind: sentry.TestFailed, Package: "github.com/a/b/machine", Test: "TestPost/empty"},
			failed(`"github.com/a/b/machine","TestPost/empty"`) + `"value":"TestPost/empty","module":"github.com/a/b/machine",` +
				handled + `}]}`,
		},
		"package": {
			sentry.Event{Environment: "test", Kind: sentry.TestFailed, Package: "github.com/a/b/machine"},
			failed(`"github.com/a/b/machine",""`) + `"value":"(the package)",` +
				`"module":"github.com/a/b/machine",` + handled + `}]}`,
		},
		"more": {
			sentry.Event{Environment: "test", Kind: sentry.TestFailed, More: 5},
			failed(`"more"`) + `"value":"5 more",` + handled + `}]}`,
		},
	} {
		s := sentrytest.Serve(t, "")
		c.event.Program, c.event.Version, c.event.At = "lamp", "v1", at
		if err := sentry.Send(t.Context(), s.DSN("7"), c.event); err != nil {
			t.Fatal(err)
		}
		if r := got(t, s); r.Text != sentrytest.Text(c.want) {
			t.Errorf("%s: the request is\n%s\nwant\n%s", name, r.Text, sentrytest.Text(c.want))
		}
	}
}

// The variables that the library reads by itself are not read.
func TestNotTheEnvironment(t *testing.T) {
	s := sentrytest.Serve(t, "")
	t.Setenv("SENTRY_DSN", s.DSN("7"))
	t.Setenv("SENTRY_ENVIRONMENT", "canary")
	t.Setenv("SENTRY_RELEASE", "canary")
	t.Setenv("GITHUB_SHA", "canary")
	if err := sentry.Send(t.Context(), "", sentry.Event{Program: "lamp", Kind: crash.Panic}); err != nil {
		t.Fatal(err)
	}
	if len(s.Got) != 0 {
		t.Fatal("without a DSN something was sent")
	}
	if err := sentry.Send(t.Context(), s.DSN("7"), sentry.Event{Program: "lamp", Kind: crash.Panic}); err != nil {
		t.Fatal(err)
	}
	if r := got(t, s); strings.Contains(r.Raw, "canary") {
		t.Error(r.Raw)
	}
}

func TestDSN(t *testing.T) {
	s := sentrytest.Serve(t, "")
	if err := sentry.Send(t.Context(), s.DSN("pre/fix/7"), sentry.Event{Kind: crash.Panic}); err != nil {
		t.Fatal(err)
	}
	if r := got(t, s); !strings.HasPrefix(r.Raw, "POST /pre/fix/api/7/envelope/ HTTP/1.1\r\n") {
		t.Error(r.Raw)
	}
	for _, dsn := range []string{"http://127.0.0.1/7", "http://public@127.0.0.1/", "ftp://public@127.0.0.1/7", "://"} {
		if err := sentry.Send(t.Context(), dsn, sentry.Event{Kind: crash.Panic}); err == nil {
			t.Errorf("%s is taken", dsn)
		}
	}
}

// An answer is not answered: no second try, and no other address.
func TestOnce(t *testing.T) {
	elsewhere := sentrytest.Serve(t, "")
	for _, answer := range []string{
		"HTTP/1.1 429 Too Many Requests\r\nRetry-After: 1\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		"HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		"HTTP/1.1 307 Temporary Redirect\r\nLocation: http://" + elsewhere.Address + "/\r\nContent-Length: 0\r\n" +
			"Connection: close\r\n\r\n",
	} {
		s := sentrytest.Serve(t, answer)
		if err := sentry.Send(t.Context(), s.DSN("7"), sentry.Event{Kind: crash.Panic}); err != nil {
			t.Fatal(err)
		}
		if len(s.Got) != 1 || len(elsewhere.Got) != 0 {
			t.Errorf("%q: %d requests, %d elsewhere", answer, len(s.Got), len(elsewhere.Got))
		}
	}
}

// A Sentry that does not answer holds the sender as long as its context and no longer.
func TestContext(t *testing.T) {
	silent := sentrytest.Silent(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	over := make(chan error)
	go func() { over <- sentry.Send(ctx, silent.DSN("7"), sentry.Event{Kind: crash.Panic}) }()
	select {
	case <-silent.Got:
	case <-over:
		t.Fatal("over before the request")
	}
	cancel()
	if err := <-over; err != nil {
		t.Error(err)
	}
}
