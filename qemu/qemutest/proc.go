// SPDX-License-Identifier: BSD-3-Clause

package qemutest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Failsafe bounds each wait of the package, for a test that would otherwise hang for good.
const Failsafe = 30 * time.Second

// Proc is the test's end of a process of the fake program.
type Proc struct {
	t          *testing.T
	heard      func(*Proc, json.RawMessage)
	PID, PGID  int
	Stray      int // the process it left behind, 0 for none
	Args       []string
	Dir        string // the directory it was started in
	conn       net.Conn
	wmu        sync.Mutex // the lines to the fake, the first of which is the go its start waits for
	mu         sync.Mutex
	saw        []string
	sawFull    []string
	typedText  bytes.Buffer
	typedMore  chan struct{}
	sawMore    chan struct{}
	mismatched string
	waitsAt    int    // the step of a played recording that holds the next command the monitor waits for
	waitsFor   string // that command
	typedAt    int    // the step of the last typing that the console took, -1 for none
	waitsMore  chan struct{}
	pong       chan struct{}
	Gone       chan struct{} // closed once the connection to it ended, which its end does
}

func newProc(t *testing.T, conn net.Conn, heard func(*Proc, json.RawMessage)) (*Proc, bool) {
	f := &Proc{t: t, heard: heard, conn: conn, pong: make(chan struct{}, 1), Gone: make(chan struct{}),
		typedMore: make(chan struct{}, 1), sawMore: make(chan struct{}, 1), waitsMore: make(chan struct{}, 1), typedAt: -1}
	r := bufio.NewReader(conn)
	line, err := r.ReadBytes('\n')
	var hello struct {
		Hello int
		Pgid  int
		Stray int
		Args  []string
		Dir   string
	}
	if err != nil || json.Unmarshal(line, &hello) != nil {
		conn.Close()
		return nil, false
	}
	f.PID, f.PGID, f.Stray, f.Args, f.Dir = hello.Hello, hello.Pgid, hello.Stray, hello.Args, hello.Dir
	go f.read(r)
	return f, true
}

func wake(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func (f *Proc) read(r *bufio.Reader) {
	defer close(f.Gone)
	defer f.conn.Close() // first, so that it is closed once Gone is
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var m struct {
			Saw      string
			Args     json.RawMessage
			Typed    string
			Pong     bool
			Mismatch string
			WaitsAt  *int
			Command  string
			TypedAt  *int
			Player   json.RawMessage
		}
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		// Called before the next line is read, so that Heard returns only once it has been taken.
		if m.Player != nil {
			if f.heard != nil {
				f.heard(f, m.Player)
			}
			continue
		}
		f.mu.Lock()
		switch {
		case m.Saw != "":
			f.saw = append(f.saw, m.Saw)
			full := m.Saw
			if string(m.Args) != "null" && m.Args != nil {
				full += " " + string(m.Args)
			}
			f.sawFull = append(f.sawFull, full)
			wake(f.sawMore)
		case m.Typed != "":
			f.typedText.WriteString(m.Typed)
			wake(f.typedMore)
		case m.Mismatch != "":
			f.mismatched = m.Mismatch
		case m.WaitsAt != nil:
			f.waitsAt, f.waitsFor = *m.WaitsAt, m.Command
			wake(f.waitsMore)
		case m.TypedAt != nil:
			f.typedAt = *m.TypedAt
		case m.Pong:
			f.pong <- struct{}{}
		}
		f.mu.Unlock()
	}
}

// Tell gives the fake a line: its Player's, if that takes it, or else one of this package's.
func (f *Proc) Tell(m map[string]any) {
	f.wmu.Lock()
	defer f.wmu.Unlock()
	f.write(m)
}

func (f *Proc) write(m map[string]any) {
	b, _ := json.Marshal(m)
	_, _ = f.conn.Write(append(b, '\n'))
}

// have tells the fake m, and returns once it has done it.
func (f *Proc) have(m map[string]any) {
	f.Tell(m)
	f.Heard()
}

// Event has the fake send the monitor's event name with data.
func (f *Proc) Event(name, data string) {
	f.Tell(map[string]any{"send": json.RawMessage(`{"timestamp": {"seconds": 1, "microseconds": 2}, "event": "` + name +
		`", "data": ` + data + `}`)})
}

func (f *Proc) GuestShutdown() { f.Event("SHUTDOWN", `{"guest": true, "reason": "guest-shutdown"}`) }
func (f *Proc) GuestReset()    { f.Event("RESET", `{"guest": true, "reason": "guest-reset"}`) }

// Heard returns once the fake has done everything the test told it, and the test has taken everything the fake said before.
func (f *Proc) Heard() {
	f.Tell(map[string]any{"ping": true})
	select {
	case <-f.pong:
	case <-f.Gone:
	case <-time.After(Failsafe):
		f.t.Fatal("the fake did not answer")
	}
}

// Sync returns what the fake has been asked since the last call, once everything the test told it has been done.
func (f *Proc) Sync() []string {
	f.Heard()
	f.mu.Lock()
	defer f.mu.Unlock()
	saw := f.saw
	f.saw, f.sawFull = nil, nil
	return saw
}

// SyncFull is Sync with each command's arguments after its name, as the compact JSON that they were sent as.
func (f *Proc) SyncFull() []string {
	f.Heard()
	f.mu.Lock()
	defer f.mu.Unlock()
	saw := f.sawFull
	f.saw, f.sawFull = nil, nil
	return saw
}

func (f *Proc) Alive() bool { return syscall.Kill(f.PID, 0) == nil }

// Die kills it from outside, as a crash does, and returns once it is gone.
func (f *Proc) Die() {
	_ = syscall.Kill(f.PID, syscall.SIGKILL)
	<-f.Gone
}

// Monitor has the fake answer each command of its human monitor with output from now on.
func (f *Proc) Monitor(output string) {
	f.have(map[string]any{"monitor": output})
}

// MonitorFor has the fake answer the command line of its human monitor with output from now on, whatever Monitor says.
func (f *Proc) MonitorFor(command, output string) {
	f.have(map[string]any{"monitor": output, "monitorFor": command})
}

// HoldMonitor has the fake keep its answer to each command of its human monitor from now on, until ReleaseMonitor.
func (f *Proc) HoldMonitor() {
	f.have(map[string]any{"holdMonitor": true})
}

// ReleaseMonitor has it give the answers it keeps, and the next at once.
func (f *Proc) ReleaseMonitor() {
	f.have(map[string]any{"releaseMonitor": true})
}

// Status has the fake answer query-status with the run state given from now on.
func (f *Proc) Status(state string) {
	f.have(map[string]any{"status": state})
}

// Listen has a deaf fake read what is typed at its console from now on.
func (f *Proc) Listen() { f.Tell(map[string]any{"listen": true}) }

// GoOn lets the console of a fake that plays a recording go on past the next reset, once its runner has seen that.
func (f *Proc) GoOn() { f.Tell(map[string]any{"goOn": true}) }

// Typed waits until text has been typed at its console, and says what.
func (f *Proc) Typed(n int) string {
	for {
		f.mu.Lock()
		got := f.typedText.String()
		f.mu.Unlock()
		if len(got) >= n {
			return got
		}
		select {
		case <-f.typedMore:
		case <-time.After(Failsafe):
			f.t.Fatal("nothing typed")
		}
	}
}

// Mismatch is what a fake that plays a recording found other than the recording's next message, once it has said so, or
// else the command that the recording has sent before a typing the console has taken, which has not been sent by the
// time the fake is gone or the failsafe passes; empty when there is neither.
func (f *Proc) Mismatch() string {
	f.Heard()
	timeout := time.After(Failsafe)
	for last := false; ; {
		f.mu.Lock()
		mismatched, missing, command := f.mismatched, f.waitsAt < f.typedAt, f.waitsFor
		f.mu.Unlock()
		switch {
		case mismatched != "":
			return mismatched
		case !missing:
			return ""
		case last:
			return "a recorded command never sent: " + command
		}
		// The command may have been sent and the fake not yet have read it.
		select {
		case <-f.waitsMore:
		case <-f.Gone:
			last = true
		case <-timeout:
			last = true
		}
	}
}

// Await waits until a command named name has been seen since the last Sync, and leaves what it saw to be taken by Sync.
func (f *Proc) Await(name string) { f.t.Helper(); f.AwaitN(name, 1) }

// AwaitN waits until n commands named name have been seen since the last Sync.
func (f *Proc) AwaitN(name string, n int) {
	f.t.Helper()
	for {
		f.mu.Lock()
		seen := 0
		for _, saw := range f.saw {
			if saw == name {
				seen++
			}
		}
		f.mu.Unlock()
		if seen >= n {
			return
		}
		select {
		case <-f.sawMore:
		case <-time.After(Failsafe):
			f.t.Fatalf("the fake was asked %q %d times, not %d", name, seen, n)
		}
	}
}

// Write has the fake write text to its console. It returns at once; Sync returns once the fake has written it all, which
// is when whoever reads the console has taken it.
func (f *Proc) Write(text string) { f.Tell(map[string]any{"console": text}) }
