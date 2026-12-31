// SPDX-License-Identifier: BSD-3-Clause

package qmp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/clock"
)

func TestNegotiation(t *testing.T) {
	t.Run("opens", func(t *testing.T) {
		open(t, clock.NewDriven(epoch), nil)
	})
	for _, c := range []struct {
		name   string
		script func(p *remote)
	}{
		{"an event for a greeting", func(p *remote) {
			_ = p.send(`{"event": "RESET", "data": {"guest": false}}`)
		}},
		{"a greeting without a version", func(p *remote) { _ = p.send(`{"QMP": {"capabilities": []}}`) }},
		{"a version without a micro", func(p *remote) {
			_ = p.send(`{"QMP": {"version": {"qemu": {"minor": 1, "major": 11}}}}`)
		}},
		{"a refusal of the capabilities", func(p *remote) {
			_ = p.send(greetLine)
			_, _ = p.r.ReadBytes('\n')
			_ = p.send(`{"error": {"class": "GenericError", "desc": "no"}, "id": 1}`)
		}},
		{"an answer to another command", func(p *remote) {
			_ = p.send(greetLine)
			_, _ = p.r.ReadBytes('\n')
			_ = p.send(`{"return": {}, "id": 7}`)
		}},
		{"a monitor that goes", func(p *remote) { p.conn.Close() }},
		{"a monitor that goes after greeting", func(p *remote) {
			_ = p.send(greetLine)
			_, _ = p.r.ReadBytes('\n')
			p.conn.Close()
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, b := net.Pipe()
			defer b.Close()
			p := newRemote(t, b)
			go c.script(p)
			if cl, err := New(t.Context(), a, Options{Clock: clock.NewDriven(epoch)}); !isBroken(err) || cl != nil {
				t.Fatalf("New gave %v, %v", cl, err)
			}
			if !p.ended() {
				t.Error("the stream was left open")
			}
		})
	}
	t.Run("events before the answer are counted, and handled first and in order", func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		p := newRemote(t, b)
		go func() {
			_ = p.send(greetLine)
			_, _ = p.r.ReadBytes('\n')
			_ = p.send(`{"event": "RESUME"}`)
			_ = p.send(`{"event": "RESET", "data": {"guest": true}}`)
			_ = p.send(`{"return": {}, "id": 1}`)
			_ = p.send(`{"event": "STOP"}`)
		}()
		h, got := events()
		c, err := New(t.Context(), a, Options{Clock: clock.NewDriven(epoch), Handler: h})
		if err != nil {
			t.Fatalf("New = %v", err)
		}
		defer c.Close()
		if c.Seen("RESET") != 1 {
			t.Error("the event is not counted")
		}
		for _, want := range []string{"RESUME", "RESET", "STOP"} {
			if e := <-got; e.Name != want {
				t.Errorf("the event is %s, want %s", e.Name, want)
			}
		}
	})
	t.Run("events without end before the answer", func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		p := newRemote(t, b)
		go func() {
			_ = p.send(greetLine)
			_, _ = p.r.ReadBytes('\n')
			for p.send(`{"event": "STOP"}`) == nil {
			}
		}()
		if _, err := New(t.Context(), a, Options{Clock: clock.NewDriven(epoch)}); !isBroken(err) {
			t.Fatalf("New = %v", err)
		}
	})
	t.Run("a minute that ends just as the last answer has come", func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		p, clk := newRemote(t, b), clock.NewDriven(epoch)
		go p.greet()
		_, err := New(t.Context(), &afterRead{Conn: a, ends: `{"return": {}, "id": 1}` + "\r\n",
			do: func() { clk.Advance(greetTime) }}, Options{Clock: clk})
		if !errors.Is(err, ErrLate) {
			t.Fatalf("New = %v, want ErrLate", err)
		}
	})
	t.Run("a monitor that says nothing", func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		p := newRemote(t, b)
		clk := clock.NewDriven(epoch)
		out := make(chan error, 1)
		go func() { _, err := New(t.Context(), a, Options{Clock: clk}); out <- err }()
		if err := clk.BlockUntil(1, time.Minute); err != nil {
			t.Fatal(err)
		}
		clk.Advance(greetTime - 1)
		select {
		case err := <-out:
			t.Fatalf("New gave up early: %v", err)
		default:
		}
		clk.Advance(1)
		if err := <-out; !errors.Is(err, ErrLate) {
			t.Fatalf("New gave %v", err)
		}
		if !p.ended() {
			t.Error("the stream was left open")
		}
	})
}

// afterRead calls do once it has read what ends so, before the reader has it.
type afterRead struct {
	net.Conn
	ends string
	do   func()
}

func (r *afterRead) Read(b []byte) (int, error) {
	n, err := r.Conn.Read(b)
	if strings.HasSuffix(string(b[:n]), r.ends) {
		r.do()
	}
	return n, err
}

func TestExecute(t *testing.T) {
	t.Run("sends the command and takes its answer", func(t *testing.T) {
		c, p := open(t, clock.NewDriven(epoch), nil)
		for i, name := range []string{"query-status", "cont"} {
			out := ask(c, name)
			s := p.recv()
			if s.Execute != name || s.Arguments != nil || s.ID != i+2 {
				t.Fatalf("sent %+v", s)
			}
			p.reply(s.ID, `{"status": "running", "other": [1]}`)
			p.mustSend(`{"event": "A", "data": "` + strings.Repeat("z", 200) + `"}`)
			if err := <-out; err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("sends the arguments of a command as a JSON object, and none where it has none", func(t *testing.T) {
		c, p := open(t, clock.NewDriven(epoch), nil)
		out := make(chan error, 1)
		go func() {
			out <- c.Run(t.Context(), "device_add", map[string]any{"id": "usb1", "port": "1", "read-only": true})
		}()
		s := p.recv()
		if s.Execute != "device_add" || string(s.Arguments) != `{"id":"usb1","port":"1","read-only":true}` || s.ID != 2 {
			t.Fatalf("sent %+v", s)
		}
		p.reply(s.ID, `{}`)
		if err := <-out; err != nil {
			t.Fatal(err)
		}
		go func() { out <- c.Run(t.Context(), "cont", nil) }()
		if s := p.recv(); s.Arguments != nil || s.Execute != "cont" {
			t.Fatalf("sent %+v", s)
		}
	})
	t.Run("a refusal leaves the stream as it was", func(t *testing.T) {
		c, p := open(t, clock.NewDriven(epoch), nil)
		out := ask(c, "nope")
		s := p.recv()
		p.mustSend(`{"id": 2, "error": {"class": "CommandNotFound", "desc": "secret words"}}`)
		err := <-out
		if no, ok := errors.AsType[*Refusal](err); !ok || *no != (Refusal{"CommandNotFound", "secret words"}) ||
			!errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("got %v", err)
		}
		out = ask(c, "nope")
		p.recv()
		p.mustSend(`{"id": 3, "error": "secret"}`)
		if no, ok := errors.AsType[*Refusal](<-out); !ok || *no != (Refusal{}) {
			t.Fatalf("a refusal of another shape: %+v", no)
		}
		out = ask(c, "cont")
		p.reply(p.recv().ID, `{}`)
		if err := <-out; err != nil || s.ID != 2 {
			t.Fatal(err)
		}
	})
	t.Run("one at a time", func(t *testing.T) {
		c, p := open(t, clock.NewDriven(epoch), nil)
		var asked []<-chan error
		for range 100 {
			asked = append(asked, ask(c, "a"))
		}
		for range asked {
			p.reply(p.recv().ID, `{}`)
		}
		for _, a := range asked {
			if err := <-a; err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("an answer counts though the stream breaks right after it", func(t *testing.T) {
		for range 200 {
			c, p := open(t, clock.NewDriven(epoch), nil)
			out := ask(c, "cont")
			p.recv()
			p.mustSend(`{"return": {}, "id": 2}` + "\n" + "nonsense")
			if err := <-out; err != nil {
				t.Fatal(err)
			}
		}
		// Both are there before the caller looks.
		c, p := &Client{dead: make(chan struct{})}, &call{ans: make(chan message, 1)}
		close(c.dead)
		for id := range 100 {
			p.ans <- message{id: id}
			if m, err := c.answer(t.Context(), p); err != nil || m.id != id {
				t.Fatalf("the answer is %d, %v, want %d", m.id, err, id)
			}
		}
	})
	t.Run("arguments that do not marshal are refused, and nothing is sent", func(t *testing.T) {
		c, p := open(t, clock.NewDriven(epoch), nil)
		err := c.Run(t.Context(), "cont", make(chan int))
		if no, ok := errors.AsType[*Refusal](err); !ok || *no != (Refusal{}) || !errors.Is(err, ErrRefused) {
			t.Errorf("Run = %#v, want an empty Refusal", err)
		}
		out := ask(c, "stop")
		if s := p.recv(); s.Execute != "stop" {
			t.Errorf("the monitor was sent %q", s.Execute)
		}
		p.reply(2, `{}`)
		if err := <-out; err != nil {
			t.Error(err)
		}
	})
}

// A stream that breaks answers every command, the one in flight and each after it, with ErrBroken, and is closed.
func TestBreaks(t *testing.T) {
	long := strings.Repeat(" ", maxLine+1) + `{"event": "X"}`
	for _, c := range []struct {
		name string
		do   func(p *remote)
	}{
		{"an answer to another command", func(p *remote) { p.reply(9, `{}`) }},
		{"a malformed line", func(p *remote) { p.mustSend(`{"return": `) }},
		{"a line that is nothing", func(p *remote) { p.mustSend(`{"timestamp": {}}`) }},
		{"a second greeting", func(p *remote) { p.mustSend(greetLine) }},
		{"an overlong line", func(p *remote) { _ = p.send(long) }},
		{"the end of the stream", func(p *remote) { p.conn.Close() }},
		{"a line cut short by the end", func(p *remote) { _, _ = p.conn.Write([]byte(`{"event"`)); p.conn.Close() }},
	} {
		t.Run(c.name+" with a command in flight", func(t *testing.T) {
			cl, p := open(t, clock.NewDriven(epoch), nil)
			out := ask(cl, "cont")
			p.recv()
			c.do(p)
			if err := <-out; !isBroken(err) {
				t.Fatalf("the command in flight gave %v", err)
			}
			if err := cl.Run(t.Context(), "cont", nil); !isBroken(err) {
				t.Fatalf("the next gave %v", err)
			}
			if cl.Unanswered() {
				t.Error("the command is told as one that ran out of time")
			}
			if !p.ended() {
				t.Error("the stream was left open")
			}
		})
	}
	t.Run("an answer when none is asked for", func(t *testing.T) {
		cl, p := open(t, clock.NewDriven(epoch), nil)
		p.reply(2, `{}`)
		<-cl.Done()
		if err := cl.Run(t.Context(), "cont", nil); !isBroken(err) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a write that fails", func(t *testing.T) {
		a, b := net.Pipe()
		p := newRemote(t, b)
		played := make(chan bool, 1)
		go func() { played <- p.greet() }()
		f := &failing{Conn: a}
		cl, err := New(t.Context(), f, Options{Clock: clock.NewDriven(epoch)})
		if err != nil || !<-played {
			t.Fatal("did not open", err)
		}
		defer cl.Close()
		f.armed.Store(true)
		if err := cl.Run(t.Context(), "cont", nil); !isBroken(err) {
			t.Fatalf("got %v", err)
		}
		<-cl.Done()
		if !p.ended() {
			t.Error("the stream was left open")
		}
	})
	t.Run("a line one byte too long, ended by a bare newline", func(t *testing.T) {
		cl, p := open(t, clock.NewDriven(epoch), nil)
		go p.conn.Write([]byte(`{"event": "X"}` + strings.Repeat(" ", maxLine-len(`{"event": "X"}`)+1) + "\n"))
		<-cl.Done()
		if !p.ended() {
			t.Error("the stream was left open")
		}
	})
	t.Run("a line of the maxLine length is read", func(t *testing.T) {
		h, got := events()
		_, p := open(t, clock.NewDriven(epoch), h)
		const head, tail = `{"event": "BIG", "data": {"k": 1}, "x": "`, `"}`
		pad := maxLine - len(head) - len(tail)
		p.mustSend(head + strings.Repeat("x", pad) + tail)
		if e := <-got; e.Name != "BIG" || string(e.Data) != `{"k": 1}` {
			t.Fatalf("got %q with %q", e.Name, e.Data)
		}
	})
}

// late is a clock whose timers a test fires by hand.
type late struct {
	clock.Clock
	fires chan func()
}

func (l late) AfterFunc(d time.Duration, f func()) clock.Timer {
	l.fires <- f
	return l.Clock.AfterFunc(d, func() {})
}

func TestTimeout(t *testing.T) {
	t.Run("a command left unanswered breaks the stream", func(t *testing.T) {
		clk := clock.NewDriven(epoch)
		h, got := events()
		c, p := open(t, clk, h)
		out := ask(c, "cont")
		id := p.recv().ID
		if err := clk.BlockUntil(1, time.Minute); err != nil {
			t.Fatal(err)
		}
		clk.Advance(answerTime)
		if err := <-out; !isBroken(err) {
			t.Fatalf("got %v", err)
		}
		if !p.ended() {
			t.Error("the stream was left open")
		}
		if p.send(`{"return": {}, "id": `+strconv.Itoa(id)+`}`) == nil {
			t.Error("a late answer was taken")
		}
		if err := c.Run(t.Context(), "cont", nil); !isBroken(err) {
			t.Fatalf("the next gave %v", err)
		}
		<-c.Done()
		if !c.Unanswered() {
			t.Error("the command is not told as unanswered")
		}
		if len(got) != 0 {
			t.Error("an event came from nowhere")
		}
	})
	t.Run("a command that is answered stops its timer", func(t *testing.T) {
		clk := clock.NewDriven(epoch)
		c, p := open(t, clk, nil)
		out := ask(c, "cont")
		p.reply(p.recv().ID, `{}`)
		if err := <-out; err != nil {
			t.Fatal(err)
		}
		if n := clk.Waiters(); n != 0 {
			t.Fatalf("%d timers left", n)
		}
	})
	t.Run("a timer that fires as the answer comes does nothing", func(t *testing.T) {
		c, _ := open(t, clock.NewDriven(epoch), nil)
		if c.expire(new(call)); c.Broken() {
			t.Error("a command that was answered broke the stream")
		}
	})
	// After a stop of this whole program, the timer fires though the answer has long been there.
	t.Run("an answer that nobody could read in time", func(t *testing.T) {
		clk := late{clock.NewDriven(epoch), make(chan func(), 1)}
		c, p := open(t, clk, nil)
		<-clk.fires // that of the greeting
		out := ask(c, "cont")
		id := p.recv().ID
		(<-clk.fires)()
		p.reply(id, `{}`)
		if err := <-out; err != nil {
			t.Error(err)
		}
	})
	t.Run("a writer the monitor does not read", func(t *testing.T) {
		clk := clock.NewDriven(epoch)
		c, p := open(t, clk, nil)
		out := ask(c, "cont")
		if err := clk.BlockUntil(1, time.Minute); err != nil {
			t.Fatal(err)
		}
		clk.Advance(answerTime)
		if err := <-out; !isBroken(err) {
			t.Fatalf("got %v", err)
		}
		if !p.ended() {
			t.Error("the stream was left open")
		}
	})
}

func TestClose(t *testing.T) {
	t.Run("ends a command in flight and every later one", func(t *testing.T) {
		clk := clock.NewDriven(epoch)
		c, p := open(t, clk, nil)
		out := ask(c, "cont")
		p.recv()
		c.Close()
		if err := <-out; !isBroken(err) {
			t.Fatalf("got %v", err)
		}
		if n := clk.Waiters(); n != 0 {
			t.Errorf("%d timers left", n)
		}
		if err := c.Run(t.Context(), "cont", nil); !isBroken(err) {
			t.Fatalf("the next gave %v", err)
		}
		if !p.ended() {
			t.Error("the stream was left open")
		}
		<-c.Done()
		c.Close()
	})
	t.Run("from many goroutines at once", func(t *testing.T) {
		c, p := open(t, clock.NewDriven(epoch), nil)
		out := ask(c, "cont")
		p.recv()
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(2)
			go func() { defer wg.Done(); c.Close() }()
			go func() { defer wg.Done(); _ = c.Run(t.Context(), "cont", nil) }()
		}
		wg.Wait()
		if err := <-out; !isBroken(err) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("returns once a write that nobody reads has stopped", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			defer b.Close()
			go newRemote(t, b).greet()
			slow := &lagging{Conn: a}
			c, err := New(t.Context(), slow, Options{})
			if err != nil {
				t.Fatal(err)
			}
			out := ask(c, "cont")
			synctest.Wait()
			slow.lagWrites.Store(true)
			c.Close()
			if !slow.wrote.Load() {
				t.Error("Close returned with the write still running")
			}
			<-out
		})
	})
	t.Run("returns once the reader has stopped", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			defer b.Close()
			p := newRemote(t, b)
			played := make(chan bool, 1)
			go func() { played <- p.greet() }()
			slow := &lagging{Conn: a}
			c, err := New(t.Context(), slow, Options{Clock: clock.NewDriven(epoch)})
			if err != nil || !<-played {
				t.Fatal("did not open", err)
			}
			slow.mu.Lock()
			slow.lag = true
			slow.mu.Unlock()
			c.Close()
			slow.mu.Lock()
			defer slow.mu.Unlock()
			if !slow.stopped {
				t.Error("Close returned with the reader still running")
			}
		})
	})
	t.Run("leaves no goroutine", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h, got := events()
			c, p := open(t, clock.NewDriven(epoch), h)
			p.mustSend(`{"event": "RESET"}`)
			out := ask(c, "cont")
			p.reply(p.recv().ID, `{}`)
			if err := <-out; err != nil {
				t.Fatal(err)
			}
			<-got
			c.Close()
			<-c.Done()
		})
	})
	t.Run("leaves no goroutine when the stream ended on its own", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, p := open(t, clock.NewDriven(epoch), nil)
			p.conn.Close()
			<-c.Done()
		})
	})
}

// failing is a stream whose writes fail once armed.
type failing struct {
	net.Conn
	armed atomic.Bool
}

func (f *failing) Write(b []byte) (int, error) {
	if f.armed.Load() {
		return 0, io.ErrClosedPipe
	}
	return f.Conn.Write(b)
}

// lagging is a stream whose reads, once lag is set, end only some time after they are interrupted, and whose writes do so once
// lagWrites is.
type lagging struct {
	net.Conn
	mu      sync.Mutex
	lag     bool
	stopped bool

	lagWrites, wrote atomic.Bool
}

func (l *lagging) Write(b []byte) (int, error) {
	n, err := l.Conn.Write(b)
	if err != nil && l.lagWrites.Load() {
		time.Sleep(time.Second)
		l.wrote.Store(true)
	}
	return n, err
}

func (l *lagging) Read(b []byte) (int, error) {
	n, err := l.Conn.Read(b)
	l.mu.Lock()
	lag := l.lag
	l.mu.Unlock()
	if err != nil && lag {
		time.Sleep(time.Second)
		l.mu.Lock()
		l.stopped = true
		l.mu.Unlock()
	}
	return n, err
}

func TestQuery(t *testing.T) {
	t.Run("an answer gives its value", func(t *testing.T) {
		c, p := open(t, clock.NewDriven(epoch), nil)
		type result struct {
			value string
			err   error
		}
		got := make(chan result, 1)
		go func() {
			v, err := c.Query(t.Context(), "qom-get", map[string]any{"property": "x"})
			got <- result{string(v), err}
		}()
		s := p.recv()
		if s.Execute != "qom-get" || string(s.Arguments) != `{"property":"x"}` {
			t.Fatalf("the monitor was sent %+v", s)
		}
		p.reply(s.ID, `true`)
		if r := <-got; r.err != nil || r.value != "true" {
			t.Errorf("Query gave %q, %v, want true", r.value, r.err)
		}
	})
	t.Run("a refusal is a refusal and leaves the client as it was", func(t *testing.T) {
		c, p := open(t, clock.NewDriven(epoch), nil)
		out := make(chan error, 1)
		go func() { _, err := c.Query(t.Context(), "qom-get", nil); out <- err }()
		p.mustSend(`{"error": {"class": "GenericError", "desc": "no"}, "id": ` + strconv.Itoa(p.recv().ID) + `}`)
		if err := <-out; !errors.Is(err, ErrRefused) {
			t.Fatalf("Query = %v, want ErrRefused", err)
		}
		next := ask(c, "cont")
		p.reply(p.recv().ID, `{}`)
		if err := <-next; err != nil {
			t.Errorf("the next command = %v after a refusal, want it to run", err)
		}
	})
	t.Run("an answer counts the events read before it, in the stream's order", func(t *testing.T) {
		c, p := open(t, clock.NewDriven(epoch), nil)
		type result struct {
			seen uint64
			err  error
		}
		got := make(chan result, 1)
		go func() { _, n, err := c.QueryCounting(t.Context(), "qom-get", nil, "RESET"); got <- result{n, err} }()
		s := p.recv()
		p.mustSend(`{"event": "STOP"}`)
		p.mustSend(`{"event": "RESET", "data": {"guest": true}}`)
		p.mustSend(`{"event": "RESET", "data": {"guest": false}}`)
		p.reply(s.ID, `false`)
		p.mustSend(`{"event": "RESET", "data": {"guest": true}}`)
		if r := <-got; r.err != nil || r.seen != 2 {
			t.Fatalf("Query counted %d, %v, want the 2 that came before the answer", r.seen, r.err)
		}
		next := make(chan uint64, 1)
		go func() { _, n, _ := c.QueryCounting(t.Context(), "qom-get", nil, "RESET"); next <- n }()
		p.reply(p.recv().ID, `false`)
		if n := <-next; n != 3 || c.Seen("RESET") != 3 || c.Seen("STOP") != 1 || c.Seen("OTHER") != 0 {
			t.Errorf("the next answer counted %d, Seen RESET %d STOP %d, want 3, 3 and 1", n, c.Seen("RESET"), c.Seen("STOP"))
		}
	})
	t.Run("a monitor with more names of events than can be counted breaks the stream", func(t *testing.T) {
		h, got := events()
		c, p := open(t, clock.NewDriven(epoch), h)
		for i := range maxNames {
			p.mustSend(`{"event": "E` + strconv.Itoa(i) + `"}`)
			<-got
		}
		p.mustSend(`{"event": "E0"}`)
		if <-got; c.Seen("E0") != 2 || c.Broken() {
			t.Fatalf("a name that is known counts %d, broken: %v", c.Seen("E0"), c.Broken())
		}
		p.mustSend(`{"event": "RESET"}`)
		if <-c.Done(); c.Unanswered() {
			t.Error("it is told as a command that ran out of time")
		}
	})
}

// A caller whose context ends leaves at once, and its command goes on without it.
func TestContext(t *testing.T) {
	t.Run("one that has ended sends nothing", func(t *testing.T) {
		c, p := open(t, clock.NewDriven(epoch), nil)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := c.Run(ctx, "stop", nil); !errors.Is(err, context.Canceled) {
			t.Errorf("Run = %v", err)
		}
		out := ask(c, "cont")
		s := p.recv()
		p.reply(s.ID, `{}`)
		if err := <-out; err != nil || s.Execute != "cont" {
			t.Errorf("the next sends %q and gives %v", s.Execute, err)
		}
	})
	t.Run("a command under way is left, and the next waits for its answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, p := open(t, clock.Real(), nil)
			left, leave := context.WithCancel(t.Context())
			first := make(chan error, 1)
			go func() { first <- c.Run(left, "stop", nil) }()
			s := p.recv()
			// One that waits for its turn is left too.
			queued := make(chan error, 1)
			go func() { queued <- c.Run(left, "never", nil) }()
			synctest.Wait()
			from := time.Now()
			leave()
			for _, out := range []chan error{first, queued} {
				if err := <-out; !errors.Is(err, context.Canceled) || time.Since(from) != 0 {
					t.Errorf("Run = %v after %v", err, time.Since(from))
				}
			}
			next := ask(c, "cont")
			sent := make(chan sent, 1)
			go func() { sent <- p.recv() }()
			synctest.Wait()
			if len(sent) != 0 {
				t.Error("the next is sent before the first is answered")
			}
			p.reply(s.ID, `{}`)
			n := <-sent
			p.reply(n.ID, `{}`)
			if err := <-next; err != nil || n.Execute != "cont" {
				t.Errorf("the next sends %q and gives %v", n.Execute, err)
			}
		})
	})
	t.Run("a command that was left still breaks the stream when its time is up", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, p := open(t, clock.Real(), nil)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			from := time.Now()
			out := make(chan error, 1)
			go func() { out <- c.Run(ctx, "stop", nil) }()
			p.recv()
			if err := <-out; !errors.Is(err, context.DeadlineExceeded) || c.Broken() {
				t.Errorf("Run = %v, broken: %v", err, c.Broken())
			}
			if err := c.Run(t.Context(), "cont", nil); !isBroken(err) || !c.Unanswered() || time.Since(from) != answerTime {
				t.Errorf("the next gives %v after %v", err, time.Since(from))
			}
		})
	})
	t.Run("a monitor that does not read holds up nobody who leaves", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, _ := open(t, clock.Real(), nil)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if err := c.Run(ctx, "stop", nil); !errors.Is(err, context.DeadlineExceeded) || c.Broken() {
				t.Errorf("Run = %v, broken: %v", err, c.Broken())
			}
		})
	})
	t.Run("New leaves a monitor that says nothing, and closes the stream", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			defer b.Close()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			from := time.Now()
			if _, err := New(ctx, a, Options{}); !errors.Is(err, context.DeadlineExceeded) || time.Since(from) != time.Second {
				t.Errorf("New = %v after %v", err, time.Since(from))
			}
			if !newRemote(t, b).ended() {
				t.Error("the stream was left open")
			}
		})
	})
	t.Run("the end of New's context is nothing to the client", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			defer b.Close()
			p := newRemote(t, b)
			go p.greet()
			ctx, cancel := context.WithCancel(t.Context())
			c, err := New(ctx, a, Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			cancel()
			synctest.Wait()
			if c.Broken() {
				t.Error("it broke the stream")
			}
		})
	})
}

// The zero options have a clock.
func TestDefaults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		p := newRemote(t, b)
		go p.greet()
		c, err := New(t.Context(), a, Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		out := ask(c, "stop")
		p.recv()
		from := time.Now()
		if err := <-out; !isBroken(err) || !c.Unanswered() || time.Since(from) != 10*time.Second {
			t.Errorf("Execute = %v after %v, want the stream broken after 10 s", err, time.Since(from))
		}
	})
}

// A line is given up once it is too long, though its end never comes: nobody holds all that a monitor writes.
func TestALineWithoutAnEnd(t *testing.T) {
	cl, p := open(t, clock.NewDriven(epoch), nil)
	n, err := p.conn.Write(bytes.Repeat([]byte{' '}, 2*maxLine))
	if err == nil || n > maxLine+8<<10 {
		t.Errorf("the client read %d bytes of the line, %v", n, err)
	}
	cl.Close()
	<-cl.Done()
}
