// SPDX-License-Identifier: BSD-3-Clause

package endpoint_test

import (
	"context"
	"flag"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/api/endpoint"
	"github.com/sineferro/libhootl/api/operator"
	"github.com/sineferro/libhootl/testing/isolate"
)

// get asks for a path of the server with a token, "" for none, and returns the status and the body.
func get(t *testing.T, s *endpoint.Server, token, path string) (int, string) {
	t.Helper()
	client, base := http.DefaultClient, s.Ready().API
	if at, is := strings.CutPrefix(base, "unix:"); is {
		dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", at)
		}
		client, base = &http.Client{Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}}, "http://unix"
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+path, nil)
	must(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(req)
	must(t, err)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	must(t, err)
	return res.StatusCode, string(body)
}

func programs(t operator.Tokens) http.Handler {
	api := operator.New(operator.Config{Token: "the token", ReadOnly: "a token that may only read"})
	if t.Admin == nil {
		return api.Handler(operator.Tokens{Admin: func() string { return "" }})
	}
	return api.Handler(t)
}

func TestProfiles(t *testing.T) {
	c := endpoint.Config{Address: "127.0.0.1:0", Token: admins, ReadToken: readers}
	off := open(t, c)
	c.Profiles = true
	on := open(t, c)
	beside, err := on.Beside("127.0.0.1:0")
	must(t, err)
	serve(t, programs, off, on, beside)
	for _, ask := range []struct {
		s           *endpoint.Server
		token, path string
		status      int
		says        string
	}{
		{off, admins, "/debug/pprof/", 404, ""},
		{off, admins, "/debug/pprof/heap", 404, ""},
		{off, admins, "/debug/pprof/profile?seconds=1", 404, ""},
		{on, admins, "/debug/pprof/", 200, "goroutine"},
		{on, admins, "/debug/pprof/goroutine?debug=1", 200, "goroutine profile:"},
		{on, admins, "/debug/pprof/heap?debug=1", 200, "heap profile:"},
		{on, admins, "/debug/pprof/profile?seconds=1", 200, ""},
		{on, admins, "/debug/pprof/symbol", 200, "num_symbols"},
		{on, admins, "/debug/pprof/trace?seconds=0.01", 200, "go 1."},
		{beside, admins, "/debug/pprof/", 200, "goroutine"},
		// The command line may have what is secret.
		{on, admins, "/debug/pprof/cmdline", 404, ""},
		{on, readers, "/debug/pprof/", 403, `{"reason":"read-only"}`},
		{on, readers, "/debug/pprof/heap", 403, `{"reason":"read-only"}`},
		{on, "", "/debug/pprof/", 401, ""},
		{on, another, "/debug/pprof/heap", 401, ""},
		// What is not below /debug/pprof/ is the program's, as before.
		{on, admins, "/debug/other", 404, ""},
		{on, "", "/v0/x", 401, ""},
	} {
		if ask.s == on && strings.Contains(ask.path, "/profile?") && flag.Lookup("test.cpuprofile").Value.String() != "" {
			continue // a process has one CPU profile at a time, and go test takes it
		}
		status, body := get(t, ask.s, ask.token, ask.path)
		if status != ask.status || !strings.Contains(body, ask.says) {
			t.Errorf("profiles %t, %s with %q: %d, want %d with %q: %.200s",
				ask.s != off, ask.path, ask.token, status, ask.status, ask.says, body)
		}
	}
}

// An API without tokens is on a unix socket, whose file says who may ask.
func TestProfilesWithoutTokens(t *testing.T) {
	s := open(t, endpoint.Config{Address: "unix:" + filepath.Join(isolate.SocketDir(t), "s"), NoTokens: true, Profiles: true})
	serve(t, programs, s)
	if status, body := get(t, s, "", "/debug/pprof/"); status != 200 {
		t.Errorf("%d: %s", status, body)
	}
	if status, _ := get(t, s, "", "/debug/pprof/cmdline"); status != 404 {
		t.Errorf("cmdline: %d", status)
	}
}
