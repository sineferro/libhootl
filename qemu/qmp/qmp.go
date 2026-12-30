// SPDX-License-Identifier: BSD-3-Clause

// Package qmp controls a running QEMU through QMP, its monitor protocol.
//
// Connect to the monitor's socket and give the connection to New. Run sends a command. Query sends one and returns its
// answer. QEMU also reports events, such as a reset of the machine. The client gives them to the handler in Options, one at
// a time and in order.
//
// QEMU carries out one command at a time. Commands from several goroutines wait for each other. When a command's context
// ends, the call returns at once, but QEMU cannot take the command back and may still carry it out. The next command waits
// until QEMU has answered it.
//
// A client breaks when QEMU ends, sends something that is not QMP, or leaves a command unanswered for 10 seconds. A broken
// client closes the connection and stays broken: every command fails with ErrBroken. Done tells when that has happened.
//
// Seen and QueryCounting count events. Use them to find out whether the machine was reset between two answers. The handler
// cannot tell, because it runs separately from the answers.
package qmp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/sineferro/libhootl/clock"
)

var (
	// ErrBroken means that the client is broken: it can run no more commands.
	ErrBroken = errors.New("qmp: stream broken")
	// ErrLate means that QEMU did not greet New in time.
	ErrLate = errors.New("qmp: no greeting in time")
	// ErrRefused means that QEMU answered a command with an error, or that the command was not sent, because its arguments do not
	// marshal. The error is a *Refusal.
	ErrRefused = errors.New("qmp: command refused")
)

// Refusal is an ErrRefused with QEMU's own error class and description. Either is empty if QEMU did not send it. Error does
// not include them, because a description may quote what the command was given.
type Refusal struct{ Class, Desc string }

func (*Refusal) Error() string { return ErrRefused.Error() }
func (*Refusal) Unwrap() error { return ErrRefused }

const (
	greetTime  = time.Minute // a busy computer is slow to start a QEMU
	answerTime = 10 * time.Second
	lastLook   = 200 * time.Millisecond // the end of answerTime
	maxLine    = 2 << 20                // the longest answers are lists of everything that a QEMU has, some hundred KiB
	maxQueue   = 1024                   // events that wait for the handler
	maxNames   = 4096                   // different names of events; QEMU has fewer than a hundred
)

// Options are the settings of a client. The zero value works.
type Options struct {
	Clock clock.Clock // measures the timeouts; nil means the real clock
	// Handler receives the events; nil drops them. While it runs, up to 1024 further events wait for it. One more breaks the
	// client, because a lost event would go unnoticed. So a handler that may take long must hand its work to somebody else.
	Handler func(Event)
}

// Event is something that QEMU reported. Data is the event's data as JSON, or nil if it has none. An event with more than 4 KiB
// of data breaks the client. QEMU's own events are far shorter.
type Event struct {
	Name string
	Data json.RawMessage
}

// Client is a connection to the monitor of one QEMU. All methods are safe for concurrent use.
type Client struct {
	// One goroutine reads, one calls the handler, and each command has one that writes it. mu guards all that they share, and
	// whoever holds turn may send.

	conn io.ReadWriteCloser
	o    Options
	r    *bufio.Reader
	buf  []byte

	// turn holds a value while a command is unanswered. The answer takes it out, not the caller, who may have left.
	turn chan struct{}
	next int // the id of the last command; for the holder of turn

	mu      sync.Mutex
	cond    *sync.Cond // the handler's goroutine waits on it for events and for the end
	pending *call
	counts  map[string]uint64 // the events read so far, by name
	queue   []Event
	broken  bool
	closed  bool
	writes  sync.WaitGroup // added to only while the client is not broken

	unanswered bool // it broke because a command ran out of time

	dead       chan struct{} // closed when the client breaks
	readerDone chan struct{}
	done       chan struct{}
}

type call struct {
	id    int
	event string // the event to count
	ans   chan message
	seen  uint64 // the count when the answer was read
	timer clock.Timer
}

// New waits for QEMU's greeting on conn, and returns a client once QEMU accepts commands. It fails with ErrLate after a
// minute without a greeting, and with the error of ctx if ctx ends first. Once New has returned, ctx has no more effect.
//
// The client owns conn. New closes it on failure, and Close closes it later. Closing conn must end its reads and writes.
func New(ctx context.Context, conn io.ReadWriteCloser, o Options) (*Client, error) {
	if o.Clock == nil {
		o.Clock = clock.Real()
	}
	if o.Handler == nil {
		o.Handler = func(Event) {}
	}
	c := &Client{conn: conn, o: o, r: bufio.NewReaderSize(conn, 4096), turn: make(chan struct{}, 1), counts: map[string]uint64{},
		dead: make(chan struct{}), readerDone: make(chan struct{}), done: make(chan struct{})}
	c.cond = sync.NewCond(&c.mu)
	late := o.Clock.AfterFunc(greetTime, c.fail)
	ended := context.AfterFunc(ctx, c.fail)
	err := c.negotiate()
	inTime, wanted := late.Stop(), ended()
	if err != nil || !wanted || !inTime { // after either end, the client is broken, though negotiate may have been just in time
		c.fail()
		switch {
		case !wanted:
			return nil, ctx.Err()
		case !inTime:
			return nil, ErrLate
		}
		return nil, ErrBroken
	}
	go c.read()
	go c.dispatch()
	return c, nil
}

func (c *Client) negotiate() error {
	if m, err := c.message(); err != nil || m.kind != greeting {
		return ErrBroken
	}
	if _, err := c.conn.Write(c.line("qmp_capabilities", nil)); err != nil {
		return err
	}
	for {
		m, err := c.message()
		switch {
		case err != nil:
			return err
		case m.kind == event: // QEMU may send events once it has the command, and so before its answer
			if err := c.push(Event{m.name, m.data}); err != nil {
				return err
			}
		case m.kind == answer && m.id == c.next && !m.refused:
			return nil
		default:
			return ErrBroken
		}
	}
}

// line is the next command as it is sent. args is a JSON object, or nil for none.
func (c *Client) line(name string, args []byte) []byte {
	c.next++
	line := `{"execute":` + strconv.Quote(name) + `,"id":` + strconv.Itoa(c.next)
	if args != nil {
		line += `,"arguments":` + string(args)
	}
	return []byte(line + "}\n")
}

// Run runs a command. args must marshal to a JSON object; nil sends no arguments.
//
// Run fails with ErrRefused if QEMU answers with an error, or if args does not marshal. The client still works after that.
// Run fails with the error of ctx once ctx ends, and with ErrBroken if the client is broken or breaks.
func (c *Client) Run(ctx context.Context, name string, args any) error {
	_, err := c.Query(ctx, name, args)
	return err
}

// Query runs a command as Run does, and returns QEMU's answer as JSON.
func (c *Client) Query(ctx context.Context, name string, args any) (json.RawMessage, error) {
	v, _, err := c.QueryCounting(ctx, name, args, "")
	return v, err
}

// QueryCounting runs a command as Query does. It also returns how many events with the given name QEMU had sent before the
// answer. If that is more than an earlier Seen, the event happened in between.
func (c *Client) QueryCounting(ctx context.Context, name string, args any, event string) (json.RawMessage, uint64, error) {
	var raw []byte
	if args != nil {
		var err error
		if raw, err = json.Marshal(args); err != nil {
			return nil, 0, new(Refusal)
		}
	}
	p, err := c.send(ctx, name, raw, event)
	if err != nil {
		return nil, 0, err
	}
	a, err := c.answer(ctx, p)
	if err != nil {
		return nil, 0, err
	}
	if a.refused {
		no := new(Refusal)
		_ = json.Unmarshal(a.why, no) // an error of another shape is a refusal without words
		return nil, p.seen, no
	}
	return a.value, p.seen, nil
}

// answer waits for the answer to p.
func (c *Client) answer(ctx context.Context, p *call) (message, error) {
	select {
	case a := <-p.ans:
		return a, nil
	case <-ctx.Done():
		return message{}, ctx.Err()
	case <-c.dead:
		select {
		case a := <-p.ans: // it was read before the client broke
			return a, nil
		default:
			return message{}, ErrBroken
		}
	}
}

// send waits for its turn and sends a command.
func (c *Client) send(ctx context.Context, name string, args []byte, event string) (*call, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	select {
	case c.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.dead:
		return nil, ErrBroken
	}
	line := c.line(name, args)
	p := &call{id: c.next, event: event, ans: make(chan message, 1)}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken {
		return nil, ErrBroken
	}
	c.pending = p
	p.timer = c.o.Clock.AfterFunc(answerTime-lastLook, func() { c.lookAgain(p) })
	// QEMU may not be reading, and the caller may have to leave before it does.
	c.writes.Go(func() {
		if _, err := c.conn.Write(line); err != nil {
			c.fail()
		}
	})
	return p, nil
}

// Seen returns how many events with the given name QEMU has sent so far.
func (c *Client) Seen(event string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counts[event]
}

// Broken reports whether the client is broken.
func (c *Client) Broken() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.broken
}

// Unanswered reports whether the client broke because QEMU did not answer a command in time.
func (c *Client) Unanswered() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unanswered
}

// lookAgain begins the last part of the time for p. If this program was stopped for longer than the whole time, the answer may be
// there, and nobody has read it yet.
func (c *Client) lookAgain(p *call) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == p && !c.broken {
		p.timer = c.o.Clock.AfterFunc(lastLook, func() { c.expire(p) })
	}
}

// expire breaks the client if p is still unanswered.
func (c *Client) expire(p *call) {
	c.mu.Lock()
	late := c.pending == p && !c.broken
	c.unanswered = c.unanswered || late
	c.mu.Unlock()
	if late {
		c.fail()
	}
}

// Done returns a channel that is closed once the client is broken and the handler has returned from its last event. Every
// event that QEMU sent before the end has then been handled, unless Close dropped it.
func (c *Client) Done() <-chan struct{} { return c.done }

// Close breaks the client and closes the connection. Events that still wait for the handler are dropped. Close does not
// wait for a handler that is running, so the handler may call Close itself. Receive from Done to wait for it. Close may be
// called more than once.
func (c *Client) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.fail()
	<-c.readerDone
	c.writes.Wait()
}

func (c *Client) fail() {
	c.mu.Lock()
	first := !c.broken
	c.broken = true
	var timer clock.Timer
	if c.pending != nil {
		timer = c.pending.timer
	}
	c.mu.Unlock()
	if first {
		if timer != nil {
			timer.Stop()
		}
		close(c.dead)
		_ = c.conn.Close()
	}
	c.cond.Broadcast()
}

// message reads and decodes the next line.
func (c *Client) message() (message, error) {
	c.buf = c.buf[:0]
	for {
		part, err := c.r.ReadSlice('\n')
		c.buf = append(c.buf, part...)
		switch {
		case len(c.buf) > maxLine+2:
			return message{}, ErrBroken
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case err != nil:
			return message{}, err
		}
		line := bytes.TrimSuffix(bytes.TrimSuffix(c.buf, []byte("\n")), []byte("\r"))
		if len(line) > maxLine {
			return message{}, ErrBroken
		}
		return decode(line)
	}
}

func (c *Client) read() {
	defer close(c.readerDone)
	for {
		m, err := c.message()
		switch {
		case err != nil:
		case m.kind == event:
			err = c.push(Event{m.name, m.data})
		case m.kind == answer:
			err = c.deliver(m)
		default:
			err = ErrBroken
		}
		if err != nil {
			c.fail()
			return
		}
	}
}

// push counts an event and queues it for the handler. At either limit the client breaks, because a dropped event or a wrong
// count would go unnoticed.
func (c *Client) push(e Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.queue) == maxQueue || c.counts[e.Name] == 0 && len(c.counts) == maxNames {
		return ErrBroken
	}
	c.counts[e.Name]++
	c.queue = append(c.queue, e)
	c.cond.Signal()
	return nil
}

func (c *Client) deliver(m message) error {
	c.mu.Lock()
	p := c.pending
	if p == nil || p.id != m.id {
		c.mu.Unlock()
		return ErrBroken
	}
	c.pending = nil
	p.seen = c.counts[p.event]
	c.mu.Unlock()
	p.timer.Stop()
	p.ans <- m
	<-c.turn
	return nil
}

func (c *Client) dispatch() {
	defer close(c.done)
	for {
		c.mu.Lock()
		for len(c.queue) == 0 && !c.broken {
			c.cond.Wait()
		}
		if len(c.queue) == 0 || c.closed {
			c.mu.Unlock()
			return
		}
		e := c.queue[0]
		c.queue[0] = Event{}
		c.queue = c.queue[1:]
		c.mu.Unlock()
		c.o.Handler(e)
	}
}
