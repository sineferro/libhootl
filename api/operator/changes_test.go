// SPDX-License-Identifier: BSD-3-Clause

package operator

import (
	"context"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/api/eventlog"
	"github.com/sineferro/libhootl/net/httpserver"
	"github.com/sineferro/libhootl/testing/isolate"
)

type rung struct {
	Seq uint64 `json:"seq" doc:"Its number."`
}

func following(l *eventlog.Log[rung]) *API {
	c := testConfig()
	c.Token = ""
	c.Calls = append(c.Calls, Call{Method: "GET", Path: "/v0/changes", ID: "changes",
		Refuses: []Reason{{http.StatusBadRequest, BadBody, "It is wrong."}},
		Do: Changes(func(ctx context.Context, q eventlog.Query) (eventlog.Changes[rung], error) {
			return l.Answer(ctx, nil, q)
		})})
	return New(c)
}

// Clients that wait for events leave places for the other calls, though nobody here asks for that.
func TestChanges(t *testing.T) {
	l := eventlog.New(8, func(e *rung, seq uint64) { e.Seq = seq })
	api := following(l)
	at := serving(t, api.Open(), httpserver.Config{Clients: 4})
	get := func(path string) (int, string) {
		r, err := http.Get(at + path)
		if err != nil {
			return 0, err.Error()
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return 0, err.Error()
		}
		return r.StatusCode, strings.TrimSpace(string(b))
	}
	followers := make(chan string, 2)
	for range 2 {
		go func() {
			status, is := get("/v0/changes?wait=1m")
			for status == http.StatusServiceUnavailable { // the test below had the place just then
				status, is = get("/v0/changes?wait=1m")
			}
			followers <- is
		}()
	}
	for { // until both wait
		status, is := get("/v0/changes?wait=1ms")
		if status == http.StatusOK {
			continue
		}
		if status != http.StatusServiceUnavailable || is != `{"reason":"busy"}` {
			t.Fatalf("one more follower gets %d %s", status, is)
		}
		break
	}
	if status, is := get("/v0/lamps"); status != http.StatusOK {
		t.Errorf("another call gets %d %s", status, is)
	}
	if status, is := get("/v0/changes"); status != http.StatusOK {
		t.Errorf("a client that does not wait gets %d %s", status, is)
	}
	if status, is := get("/v0/changes?wait=2m"); status != http.StatusBadRequest || !strings.Contains(is, `"reason":"bad-body"`) {
		t.Errorf("a wait that is too long gets %d %s", status, is)
	}
	l.Append(rung{})
	want := `{"run":"` + l.Run() + `","changes":[{"seq":1}],"seq":1,"whole":true}`
	for range 2 {
		if is := <-followers; is != want {
			t.Errorf("a follower gets %s, want %s", is, want)
		}
	}

	b, err := json.Marshal(api.Document())
	if err != nil || !strings.Contains(string(b), "`busy`: Too many clients wait") {
		t.Errorf("the document says nothing of busy: %v", err)
	}
}

func serving(t *testing.T, h http.Handler, c httpserver.Config) string {
	t.Helper()
	l, err := net.Listen("tcp", isolate.Loopback())
	if err != nil {
		t.Fatal(err)
	}
	ctx, end := context.WithCancel(t.Context())
	over := make(chan error)
	c.Handler = h
	go func() { over <- httpserver.Serve(ctx, l, c) }()
	t.Cleanup(func() {
		end()
		if err := <-over; err != nil {
			t.Error(err)
		}
	})
	return "http://" + l.Addr().String()
}
