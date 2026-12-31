// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/api/endpoint"
	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/duration"
	"github.com/sineferro/libhootl/files/sealed/sealedtest"
)

// The simulation is tested on a clock that the test advances, without HTTP.
func TestLampGoesOffByItself(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lamps")
	f := file{Rooms: []string{"hall"}, OffAfter: duration.Of(30 * time.Minute)}
	clk := clock.NewDriven(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	h, err := open(clk, f, path, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.set(lamp{"hall", true}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(29 * time.Minute)
	next, err := open(clk, f, path, slog.New(slog.DiscardHandler))
	if err != nil || !next.lamps()[0].On {
		t.Fatalf("the next run has %v; want the lamp on", err)
	}
	if !h.lamps()[0].On {
		t.Error("the lamp went off too early")
	}
	clk.Advance(time.Minute)
	if h.lamps()[0].On || h.events.Last() != 2 {
		t.Errorf("after 30 minutes: %v, and %d events; want the lamp off, and 2", h.lamps(), h.events.Last())
	}
	clk.Advance(29 * time.Minute)
	if next.lamps()[0].On {
		t.Error("30 minutes after the next run began the lamp is still on")
	}
}

func TestOffAfterIsNeeded(t *testing.T) {
	if _, err := open(clock.Real(), file{Rooms: []string{"hall"}}, "", nil); !errors.Is(err, errFile) {
		t.Errorf("without offAfter: %v", err)
	}
}

// A lamp that cannot be saved as off stays on, and is tried again.
func TestLampThatCannotBeSaved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	clk := clock.NewDriven(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	h, err := open(clk, file{Rooms: []string{"hall"}, OffAfter: duration.Of(time.Minute)}, filepath.Join(dir, "lamps"),
		slog.New(slog.NewTextHandler(&log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.set(lamp{"hall", true}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+".gone"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Minute)
	if !h.lamps()[0].On || !strings.Contains(log.String(), "cannot be saved") {
		t.Errorf("on is %v, and the log has %q", h.lamps()[0].On, log.String())
	}
	if err := os.Rename(dir+".gone", dir); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Minute)
	if h.lamps()[0].On {
		t.Error("the lamp was not tried again")
	}
}

// The version of the saved state goes up when its form changes.
func TestSavedForm(t *testing.T) {
	sealedtest.JSON[map[string]bool](t, "testdata/state.txt", saved.Version, nil)
}

// The program is tested as a user runs it, by its command line and its API.
func TestServe(t *testing.T) {
	ctx, end := context.WithCancel(t.Context())
	defer end()
	r, w := io.Pipe()
	over := make(chan exitcode.Code, 1)
	line := []string{"serve", "--token-file", filepath.Join(t.TempDir(), "token"), "lamp.yaml"}
	go func() {
		code := program.Run(ctx, root(), line, w, os.Stderr)
		w.Close() // or a program that does not start would leave the test waiting for its line
		over <- code
	}()
	var at endpoint.Ready
	if err := json.NewDecoder(r).Decode(&at); err != nil {
		t.Fatal(err)
	}
	token, err := os.ReadFile(at.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ method, path, body, want string }{
		{"POST", "/v0/lamp/switch", `{"room": "hall", "on": true}`, "204 "},
		{"GET", "/v0/lamps", "", `200 [{"room":"hall","on":true},{"room":"kitchen","on":false}]`},
		{"POST", "/v0/lamp/switch", `{"room": "cellar", "on": true}`, `404 {"reason":"no-lamp","detail":"\"cellar\""}`},
	} {
		q, err := http.NewRequestWithContext(ctx, c.method, at.API+c.path, strings.NewReader(c.body))
		if err != nil {
			t.Fatal(err)
		}
		q.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
		q.Header.Set("Content-Type", "application/json")
		answer, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(answer.Body)
		answer.Body.Close()
		if got := answer.Status[:4] + strings.TrimSpace(string(body)); err != nil || got != c.want {
			t.Errorf("%s %s: %q, %v; want %q", c.method, c.path, got, err, c.want)
		}
	}
	end()
	if code := <-over; code != exitcode.Done {
		t.Errorf("exit code %d", code)
	}
}
