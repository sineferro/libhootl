// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"encoding/json"
	"errors"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/qemu/qmp"
)

// watched is a machine without devices, and its events, a channel that is closed once there are no more.
func watched(t *testing.T, args ...string) (*machine, <-chan qmp.Event) {
	t.Helper()
	events := make(chan qmp.Event, 64)
	m := start(t, x86, qmp.Options{Handler: func(e qmp.Event) { events <- e }},
		append([]string{"-machine", "none"}, args...)...)
	go func() {
		<-m.Done()
		close(events)
	}()
	return m, events
}

func (m *machine) status() string {
	m.t.Helper()
	raw, err := m.Query(m.t.Context(), "query-status", nil)
	var is struct{ Status string }
	if err != nil || json.Unmarshal(raw, &is) != nil {
		m.t.Fatalf("query-status gives %s, %v", raw, err)
	}
	return is.Status
}

func wantEvent(t *testing.T, events <-chan qmp.Event, name string) qmp.Event {
	t.Helper()
	e, more := <-events
	if !more || e.Name != name {
		t.Fatalf("the event is %q %s, want %s", e.Name, e.Data, name)
	}
	return e
}

func TestMonitorControlsAMachine(t *testing.T) {
	m, events := watched(t, "-S")
	if got := m.status(); got != "prelaunch" {
		t.Errorf("a machine started paused is %q", got)
	}
	_, before, err := m.QueryCounting(t.Context(), "query-status", nil, "RESUME")
	if before != 0 || err != nil {
		t.Errorf("before it goes on it did %d times, %v", before, err)
	}
	m.must("cont", nil)
	wantEvent(t, events, "RESUME")
	if got := m.status(); got != "running" {
		t.Errorf("one that goes on is %q", got)
	}
	m.must("stop", nil)
	wantEvent(t, events, "STOP")
	if got := m.status(); got != "paused" || m.Seen("RESUME") != 1 || m.Seen("STOP") != 1 {
		t.Errorf("one that was stopped is %q, after %d RESUME and %d STOP", got, m.Seen("RESUME"), m.Seen("STOP"))
	}

	var no *qmp.Refusal
	if err := m.Run(t.Context(), "no-such-command", nil); !errors.As(err, &no) || no.Class != "CommandNotFound" || no.Desc == "" {
		t.Errorf("a command that is none gives %v, %+v", err, no)
	}
	err = m.Run(t.Context(), "qom-get", map[string]any{"path": "/nowhere", "property": "x"})
	if !errors.Is(err, qmp.ErrRefused) || m.Broken() {
		t.Errorf("a path that is none gives %v, and the client is broken: %v", err, m.Broken())
	}

	m.must("quit", nil)
	var end struct {
		Guest  bool
		Reason string
	}
	e := wantEvent(t, events, "SHUTDOWN")
	if json.Unmarshal(e.Data, &end) != nil || end.Guest || end.Reason != "host-qmp-quit" {
		t.Errorf("the end is told as %s", e.Data)
	}
	if left, more := <-events; more {
		t.Errorf("after its end comes %q", left.Name)
	}
	if how := m.ends(); !how.Success() {
		t.Errorf("it ended with %v", how)
	}
	if err := m.Run(t.Context(), "query-status", nil); !errors.Is(err, qmp.ErrBroken) || m.Unanswered() {
		t.Errorf("one that ended is asked with %v, unanswered: %v", err, m.Unanswered())
	}
}

// The longest list that QEMU has arrives whole.
func TestLongAnswer(t *testing.T) {
	m, _ := watched(t)
	raw, err := m.Query(t.Context(), "query-qmp-schema", nil)
	var schema []struct{ Name string }
	if err != nil || json.Unmarshal(raw, &schema) != nil || len(schema) < 100 {
		t.Fatalf("the schema is %d entries in %d bytes, %v", len(schema), len(raw), err)
	}
}

func TestMachineDiesUnderItsMonitor(t *testing.T) {
	m, events := watched(t)
	// Stopped, it takes the command and does not answer it.
	if err := syscall.Kill(m.proc.Pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	asked := make(chan error, 1)
	go func() { asked <- m.Run(t.Context(), "query-status", nil) }()
	if err := syscall.Kill(m.proc.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-m.proc.Done()
	if err := <-asked; !errors.Is(err, qmp.ErrBroken) {
		t.Errorf("the command under way ends with %v", err)
	}
	if e, more := <-events; more {
		t.Errorf("a machine that was killed says %q", e.Name)
	}
	if !m.Broken() || m.Unanswered() {
		t.Errorf("broken: %v, unanswered: %v", m.Broken(), m.Unanswered())
	}
}
