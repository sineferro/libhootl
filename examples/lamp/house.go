// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/sineferro/libhootl/api/eventlog"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/files/sealed"
)

type lamp struct {
	Room string `json:"room" doc:"Where it is."`
	On   bool   `json:"on" doc:"Whether it is lit."`
}

type event struct {
	Seq uint64    `json:"seq" doc:"The number of the event."`
	At  time.Time `json:"at" doc:"When it was, by the clock of the house."`
	lamp
}

var errNoLamp = errors.New("no such lamp")

// saved is the file that keeps the lamps. Its version changes with the type of house.on.
var saved = sealed.Format{Program: "lamp", Kind: "Lamps", Version: 1, Most: 1 << 20}

// house is the simulation. It knows neither HTTP nor the command line, and takes the time from its clock.
type house struct {
	clk    clock.Clock
	rooms  []string
	after  time.Duration
	path   string // of the saved state, "" to save nothing
	events *eventlog.Log[event]
	log    *slog.Logger

	mu  sync.Mutex
	on  map[string]bool
	off map[string]clock.Timer // of the lamps that are on
}

func open(clk clock.Clock, f file, path string, log *slog.Logger) (*house, error) {
	if f.OffAfter.Duration <= 0 {
		return nil, fmt.Errorf("%w: offAfter has to be longer than nothing", errFile)
	}
	h := &house{clk: clk, rooms: f.Rooms, after: f.OffAfter.Duration, path: path, log: log,
		on: map[string]bool{}, off: map[string]clock.Timer{},
		events: eventlog.New(1000, func(e *event, seq uint64) { e.Seq = seq })}
	if path == "" {
		return h, nil
	}
	b, err := saved.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return h, nil // the first run
	}
	was := map[string]bool{}
	if err == nil {
		err = json.Unmarshal(b, &was)
	}
	h.mu.Lock() // a timer may fire before the loop has ended
	defer h.mu.Unlock()
	for room, on := range was {
		if on && slices.Contains(h.rooms, room) {
			h.on[room] = true
			h.arm(room)
		}
	}
	return h, err
}

func (h *house) lamps() []lamp {
	h.mu.Lock()
	defer h.mu.Unlock()
	all := make([]lamp, 0, len(h.rooms))
	for _, room := range h.rooms {
		all = append(all, lamp{room, h.on[room]})
	}
	return all
}

func (h *house) set(l lamp) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.Contains(h.rooms, l.Room) {
		return errNoLamp
	}
	return h.change(l)
}

// change saves first. A client that was told of a change then finds it in the next run too. It requires h.mu, as does arm.
func (h *house) change(l lamp) error {
	next := maps.Clone(h.on)
	next[l.Room] = l.On
	if h.path != "" {
		if err := saved.Replace(h.path, func() ([]byte, error) { return json.Marshal(next) }); err != nil {
			return err
		}
	}
	h.on = next
	if t := h.off[l.Room]; t != nil {
		t.Stop()
		delete(h.off, l.Room)
	}
	if l.On {
		h.arm(l.Room)
	}
	h.events.Append(event{At: h.clk.Now(), lamp: l})
	return nil
}

func (h *house) arm(room string) {
	var t clock.Timer
	t = h.clk.AfterFunc(h.after, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.off[room] == t { // or somebody has switched the lamp since the timer fired
			if err := h.change(lamp{Room: room}); err != nil {
				h.log.Error("a lamp stays on, as its change cannot be saved", "room", room, "error", err)
				h.arm(room)
			}
		}
	})
	h.off[room] = t
}
