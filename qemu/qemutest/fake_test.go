// SPDX-License-Identifier: BSD-3-Clause

package qemutest_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/qemu/child"
	"github.com/sineferro/libhootl/qemu/qemutest"
	"github.com/sineferro/libhootl/qemu/qmp"
	"github.com/sineferro/libhootl/testing/await"
)

func TestMain(m *testing.M) {
	qemutest.Main(newLamp)
	os.Exit(m.Run())
}

// lamp is the smallest Player: one device that is on or off.
type lamp struct {
	f  *qemutest.Fake
	mu sync.Mutex
	on bool
}

func newLamp(f *qemutest.Fake, settings json.RawMessage) qemutest.Player {
	var s struct{ On bool }
	_ = json.Unmarshal(settings, &s)
	return &lamp{f: f, on: s.On}
}

func (l *lamp) level() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.on
}

func (l *lamp) set(on bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.on = on
}

func (l *lamp) Answer(c qemutest.Command) bool {
	var a struct{ On bool }
	_ = json.Unmarshal(c.Arguments, &a)
	switch c.Execute {
	case "lamp-get":
		l.f.Saw(c)
		l.f.Return(c, l.level())
	case "lamp-set":
		l.set(a.On)
		l.f.Saw(c)
		l.f.Return(c, struct{}{})
	case "lamp-break":
		l.f.Saw(c)
		l.f.Refuse(c)
	default:
		return false
	}
	return true
}

func (l *lamp) Told(line json.RawMessage) bool {
	var m struct {
		Lamp    *bool
		Look    bool
		Restart bool
	}
	_ = json.Unmarshal(line, &m)
	switch {
	case m.Lamp != nil:
		l.set(*m.Lamp)
	case m.Look:
		l.f.Say(map[string]any{"on": l.level()})
	case m.Restart:
		l.f.GuestReset()
	default:
		return false
	}
	return true
}

func (l *lamp) Reset() { l.set(false) }

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// run is a started fake, its monitor's client and what its console has said.
type run struct {
	*qemutest.Proc
	qemu    *child.Process
	client  *qmp.Client
	events  chan qmp.Event
	console *await.Output
}

func start(t *testing.T, p *qemutest.Program) (*child.Process, *await.Output) {
	t.Helper()
	console := &await.Output{}
	q, err := child.Start(child.Command{Path: p.Path, Args: child.Streams(),
		Drain: func(q *child.Process) { _, _ = io.Copy(console, q.Console) }})
	must(t, err)
	t.Cleanup(func() { q.Finish(clock.Real(), nil) })
	return q, console
}

// greeted is a fake that a client has greeted.
func greeted(t *testing.T, p *qemutest.Program) run {
	t.Helper()
	q, console := start(t, p)
	r := run{qemu: q, console: console, events: make(chan qmp.Event, 16)}
	var err error
	r.client, err = qmp.New(t.Context(), q.Monitor, qmp.Options{Handler: func(e qmp.Event) { r.events <- e }})
	must(t, err)
	t.Cleanup(r.client.Close)
	r.Proc = p.Next()
	r.Sync()
	return r
}

func (r run) ask(t *testing.T, command string, args any) string {
	t.Helper()
	got, err := r.client.Query(t.Context(), command, args)
	must(t, err)
	return string(got)
}

func (r run) event(t *testing.T) string {
	t.Helper()
	return await.Within(t, r.events, "an event").Name
}

// says is the lines of the player that the test has heard.
func says() (qemutest.Options, chan string) {
	lines := make(chan string, 16)
	return qemutest.Options{Heard: func(_ *qemutest.Proc, line json.RawMessage) { lines <- string(line) }}, lines
}

func TestPlayer(t *testing.T) {
	t.Run("a command of it", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		p.Configure(p.Path, qemutest.Conf{Player: json.RawMessage(`{"on":true}`)})
		r := greeted(t, p)
		if got := r.ask(t, "lamp-get", nil); got != "true" {
			t.Errorf("as its settings say: %s", got)
		}
		r.ask(t, "lamp-set", map[string]any{"on": false})
		if got := r.ask(t, "lamp-get", nil); got != "false" {
			t.Errorf("once set: %s", got)
		}
		var refused *qmp.Refusal
		if err := r.client.Run(t.Context(), "lamp-break", nil); !errors.As(err, &refused) || refused.Class != "GenericError" {
			t.Errorf("one that it refuses: %v", err)
		}
		if got := r.ask(t, "cont", nil); got != "{}" {
			t.Errorf("one that is not its own: %s", got)
		}
		want := []string{"lamp-get", "lamp-set", "lamp-get", "lamp-break", "cont"}
		if got := r.Sync(); !slices.Equal(got, want) {
			t.Errorf("asked %q", got)
		}
	})
	t.Run("a line of it, and what it says", func(t *testing.T) {
		o, lines := says()
		p := qemutest.NewProgram(t, o)
		r := greeted(t, p)
		r.Tell(map[string]any{"lamp": true})
		r.Tell(map[string]any{"look": true})
		r.Heard()
		select {
		case got := <-lines:
			if got != `{"on":true}` {
				t.Errorf("said %s", got)
			}
		default:
			t.Error("Heard returned before the line was taken")
		}
	})
	for name, conf := range map[string]qemutest.Conf{
		"a command that the fake hangs at is not its to answer": {Hang: "lamp-set"},
		"a command that the fake refuses is not its to answer":  {Refuse: "lamp-set", Class: "DeviceNotFound"},
	} {
		t.Run(name, func(t *testing.T) {
			o, lines := says()
			p := qemutest.NewProgram(t, o)
			p.Configure(p.Path, conf)
			r := greeted(t, p)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- r.client.Run(ctx, "lamp-set", map[string]any{"on": true}) }()
			r.Await("lamp-set")
			r.Tell(map[string]any{"look": true})
			if got := await.Within(t, lines, "the level"); got != `{"on":false}` {
				t.Errorf("the lamp was set: %s", got)
			}
			if conf.Hang != "" {
				cancel()
			}
			var refused *qmp.Refusal
			err := await.Within(t, done, "the end of the command")
			if conf.Refuse != "" && (!errors.As(err, &refused) || refused.Class != conf.Class) ||
				conf.Hang != "" && !errors.Is(err, context.Canceled) {
				t.Errorf("ran: %v", err)
			}
		})
	}
	// The monitor is read by hand: a client would not say whether an event came before or after an answer.
	for name, c := range map[string]struct {
		conf    qemutest.Conf
		restart func(*qemutest.Proc, io.Writer)
		reason  string
	}{
		"a reset that it asks for": {restart: func(f *qemutest.Proc, _ io.Writer) { f.Tell(map[string]any{"restart": true}) },
			reason: "guest-reset"},
		"a reset that is asked of the monitor": {restart: func(_ *qemutest.Proc, w io.Writer) {
			_, _ = io.WriteString(w, `{"execute":"system_reset","id":1}`+"\n")
		}, reason: "host-qmp-system-reset"},
	} {
		t.Run(name+" is done before its event is read", func(t *testing.T) {
			o, lines := says()
			p := qemutest.NewProgram(t, o)
			p.Configure(p.Path, qemutest.Conf{Player: json.RawMessage(`{"on":true}`)})
			q, _ := start(t, p)
			f := p.Next()
			monitor := bufio.NewReader(q.Monitor)
			read := func() string {
				line, err := monitor.ReadString('\n')
				must(t, err)
				return line
			}
			read() // the greeting
			c.restart(f, q.Monitor)
			if got := read(); !strings.Contains(got, `"event": "RESET"`) || !strings.Contains(got, c.reason) {
				t.Fatalf("read %s", got)
			}
			f.Tell(map[string]any{"look": true})
			if got := await.Within(t, lines, "the level"); got != `{"on":false}` {
				t.Errorf("after the event: %s", got)
			}
		})
	}
	t.Run("a silent fake resets it and tells of nothing", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		p.Configure(p.Path, qemutest.Conf{Silent: true, Player: json.RawMessage(`{"on":true}`)})
		r := greeted(t, p)
		r.ask(t, "system_reset", nil)
		if got := r.ask(t, "lamp-get", nil); got != "false" {
			t.Errorf("after the reset: %s", got)
		}
		if n := r.client.Seen("RESET"); n != 0 {
			t.Errorf("told of %d resets", n)
		}
	})
}

func TestFake(t *testing.T) {
	t.Run("the test hears of a process and of what it is asked", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		r := greeted(t, p)
		if !slices.Equal(r.Args, child.Streams()) || r.PID != r.qemu.Pid || r.PGID != r.PID || r.Dir == "" || !r.Alive() {
			t.Errorf("%q, %d, %d, %q", r.Args, r.PID, r.PGID, r.Dir)
		}
		r.ask(t, "stop", map[string]any{"a": 1})
		r.ask(t, "cont", nil)
		r.ask(t, "cont", nil)
		r.AwaitN("cont", 2)
		if got := r.SyncFull(); !slices.Equal(got, []string{`stop {"a":1}`, "cont", "cont"}) {
			t.Errorf("asked %q", got)
		}
		if got := r.Sync(); len(got) != 0 {
			t.Errorf("told twice: %q", got)
		}
		r.Die()
		await.Within(t, r.qemu.Done(), "the end of the program")
	})
	t.Run("what the test makes it say", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		p.Configure(p.Path, qemutest.Conf{Package: "mine-7"})
		r := greeted(t, p)
		if got := r.ask(t, "query-version", nil); !strings.Contains(got, `"mine-7"`) {
			t.Errorf("its version: %s", got)
		}
		r.Status("paused")
		if got := r.ask(t, "query-status", nil); !strings.Contains(got, `"status": "paused"`) {
			t.Errorf("its run state: %s", got)
		}
		r.Write("hello\r\n")
		r.console.Await(t, "hello\r\n")
		r.GuestReset()
		r.GuestShutdown()
		r.Event("STOP", "{}")
		if got := []string{r.event(t), r.event(t), r.event(t)}; !slices.Equal(got, []string{"RESET", "SHUTDOWN", "STOP"}) {
			t.Errorf("events %q", got)
		}
		r.Tell(map[string]any{"die": 3})
		await.Within(t, r.Gone, "the end of the connection")
		await.Within(t, r.qemu.Done(), "the end of the program")
		if code := r.qemu.State().ExitCode(); code != 3 {
			t.Errorf("ended with %d", code)
		}
	})
	t.Run("the human monitor", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		r := greeted(t, p)
		line := func(s string) map[string]any { return map[string]any{"command-line": s} }
		r.Monitor("all")
		r.MonitorFor("info usernet", "one")
		a := r.ask(t, "human-monitor-command", line("info usernet"))
		if b := r.ask(t, "human-monitor-command", line("x")); a != `"one"` || b != `"all"` {
			t.Errorf("%s and %s", a, b)
		}
		r.Sync()
		r.HoldMonitor()
		done := make(chan string, 1)
		go func() {
			got, _ := r.client.Query(context.Background(), "human-monitor-command", line("x"))
			done <- string(got)
		}()
		r.Await("human-monitor-command")
		select {
		case got := <-done:
			t.Fatalf("answered while held: %s", got)
		default:
		}
		r.ReleaseMonitor()
		if got := await.Within(t, done, "the answer"); got != `"all"` {
			t.Errorf("once released: %s", got)
		}
	})
	for name, c := range map[string]struct {
		conf  qemutest.Conf
		types string
		event bool
	}{
		"a device that it has, and one that goes": {types: `[{"name": "asked for"}]`, event: true},
		"a device that it has not, and one kept":  {conf: qemutest.Conf{NoType: "lamp", Keep: true}, types: `[]`},
	} {
		t.Run(name, func(t *testing.T) {
			p := qemutest.NewProgram(t, qemutest.Options{})
			p.Configure(p.Path, c.conf)
			r := greeted(t, p)
			if got := r.ask(t, "qom-list-types", map[string]any{"implements": "lamp"}); got != c.types {
				t.Errorf("types %s", got)
			}
			r.ask(t, "device_del", map[string]any{"id": "d1"})
			r.Event("STOP", "{}")
			if got := r.event(t); (got == "DEVICE_DELETED") != c.event {
				t.Errorf("the next event is %s", got)
			}
			out, err := exec.Command(p.Path, "-device", "lamp,help").Output()
			must(t, err)
			if has := strings.Contains(string(out), "lamp options:"); has != (c.conf.NoType == "") {
				t.Errorf("asked for help: %q", out)
			}
		})
	}
	t.Run("the trace events it lists", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		p.Configure(p.Path, qemutest.Conf{Events: "lamp_on\n"})
		out, err := exec.Command(p.Path, "-trace", "help").Output()
		if err != nil || string(out) != "lamp_on\n" {
			t.Errorf("%q, %v", out, err)
		}
	})
	t.Run("one that does not answer about a device does not end", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		p.Configure(p.Path, qemutest.Conf{MuteType: "lamp"})
		cmd := exec.Command(p.Path, "-device", "lamp,help")
		out, err := cmd.StdoutPipe()
		must(t, err)
		must(t, cmd.Start())
		ended := make(chan error, 1)
		go func() {
			_, _ = io.Copy(io.Discard, out)
			ended <- cmd.Wait()
		}()
		// There is no event that says it will never end.
		select {
		case err := <-ended:
			t.Errorf("ended: %v", err)
		case <-time.After(time.Second):
		}
		must(t, cmd.Process.Kill())
		await.Within(t, ended, "the end")
	})
	t.Run("starts that die", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		p.Configure(p.Path, qemutest.Conf{Die: "no such machine\n", Dies: 1})
		if out, err := exec.Command(p.Path, "-a").CombinedOutput(); err == nil || string(out) != "no such machine\n" {
			t.Errorf("the first: %q, %v", out, err)
		}
		greeted(t, p)
		if got := p.Died(p.Path); len(got) != 1 || !slices.Equal(got[0], []string{"-a"}) {
			t.Errorf("died %q", got)
		}
		if got := p.Died(p.Path + "x"); got != nil {
			t.Errorf("a program that never ran: %q", got)
		}
	})
	t.Run("no greeting", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		p.Configure(p.Path, qemutest.Conf{Hang: "greeting"})
		q, _ := start(t, p)
		f := p.Next()
		_, err := io.WriteString(q.Monitor, `{"execute":"qmp_capabilities","id":1}`+"\n")
		must(t, err)
		f.Heard()
		must(t, q.Monitor.SetReadDeadline(time.Now()))
		if n, err := q.Monitor.Read(make([]byte, 1)); n != 0 || err == nil {
			t.Errorf("read %d, %v", n, err)
		}
	})
	t.Run("what is typed, and one that is deaf until it listens", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		p.Configure(p.Path, qemutest.Conf{Deaf: true})
		r := greeted(t, p)
		_, err := r.qemu.Console.Write([]byte("ls\r"))
		must(t, err)
		r.Listen()
		if got := r.Typed(3); got != "ls\r" {
			t.Errorf("typed %q", got)
		}
	})
	t.Run("what it writes to its standard error", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		stderr := &await.Output{}
		q, err := child.Start(child.Command{Path: p.Path, Stderr: stderr})
		must(t, err)
		t.Cleanup(func() { q.Finish(clock.Real(), nil) })
		p.Next().Tell(map[string]any{"stderr": "a warning\n"})
		stderr.Await(t, "a warning\n")
	})
	t.Run("one that leaves a process behind", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		p.Configure(p.Path, qemutest.Conf{Stray: true, StrayHolds: child.MonitorFD})
		r := greeted(t, p)
		pgid, err := syscall.Getpgid(r.Stray)
		if r.Stray == 0 || err != nil || pgid == r.PGID {
			t.Errorf("left %d in group %d, %v", r.Stray, pgid, err)
		}
	})
	t.Run("what takes each process in place of Next", func(t *testing.T) {
		started := make(chan *qemutest.Proc, 1)
		p := qemutest.NewProgram(t, qemutest.Options{Started: func(f *qemutest.Proc) { started <- f }})
		q, _ := start(t, p)
		if f := await.Within(t, started, "the process"); f.PID != q.Pid {
			t.Errorf("took %d, not %d", f.PID, q.Pid)
		}
	})
}

func TestPlayedRecording(t *testing.T) {
	played := func(t *testing.T, run int) run {
		p := qemutest.NewProgram(t, qemutest.Options{})
		path := p.Root + "/recording"
		must(t, os.WriteFile(path, []byte(qemutest.MadeUp), 0o600))
		p.Configure(p.Path, qemutest.Conf{Recording: path, Run: run})
		return greeted(t, p)
	}
	t.Run("as recorded", func(t *testing.T) {
		r := played(t, 1)
		must(t, r.client.Run(t.Context(), "cont", nil))
		r.console.Await(t, "hello\r\nbye\r\n")
		if got := []string{r.event(t), r.event(t)}; !slices.Equal(got, []string{"RESUME", "SHUTDOWN"}) {
			t.Errorf("events %q", got)
		}
		if got := r.Mismatch(); got != "" {
			t.Errorf("mismatch %q", got)
		}
	})
	t.Run("the console goes on past a reset when the test says", func(t *testing.T) {
		p := qemutest.NewProgram(t, qemutest.Options{})
		path := p.Root + "/recording"
		must(t, os.WriteFile(path, []byte(`{"qemu":"11.1.3","guest":"made up"}
{"from":{"QMP":{"version":{"qemu":{"major":11,"micro":3,"minor":1}}}}}
{"to":{"execute":"qmp_capabilities"}}
{"from":{"return":{}}}
{"console":"one "}
{"from":{"event":"RESET"}}
{"console":"two"}
`), 0o600))
		p.Configure(p.Path, qemutest.Conf{Recording: path})
		r := greeted(t, p)
		r.console.Await(t, "one ")
		r.Heard()
		if got := r.console.String(); got != "one " {
			t.Fatalf("before GoOn: %q", got)
		}
		r.GoOn()
		r.console.Await(t, "one two")
	})
	t.Run("a command that was not recorded", func(t *testing.T) {
		r := played(t, 0)
		if err := r.client.Run(t.Context(), "stop", nil); err == nil {
			t.Error("answered")
		}
		await.Within(t, r.Gone, "the end of the fake")
		if got := r.Mismatch(); !strings.Contains(got, `"stop"`) {
			t.Errorf("mismatch %q", got)
		}
	})
}
