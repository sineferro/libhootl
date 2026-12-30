// SPDX-License-Identifier: BSD-3-Clause

package rmcptest

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/net/rmcp"
)

var (
	// ErrSilent means that nothing at all came within Client.Wait, or before the pong of a fence.
	ErrSilent = errors.New("rmcptest: no answer")
	// ErrAnswer means that something came, but not one right answer: it belongs to another request, it has content that an
	// answer to this request cannot have, or, with a fence, it is a second answer.
	ErrAnswer = errors.New("rmcptest: not an answer to the request")
)

// StatusError is the error of a session setup that the server refused.
type StatusError struct {
	// Answer is the payload type of the message that refused: rmcp.PayloadOpenResponse, PayloadRAKP2 or PayloadRAKP4.
	Answer uint8
	// Status is the reason in that message. It is never rmcp.StatusOK.
	Status rmcp.Status
}

func (e StatusError) Error() string {
	return fmt.Sprintf("rmcptest: status %#02x in the answer of payload type %#02x", uint8(e.Status), e.Answer)
}

// CompletionError is the completion code of a command that the server refused. It is never zero.
type CompletionError uint8

func (e CompletionError) Error() string {
	return fmt.Sprintf("rmcptest: completion code %#02x", uint8(e))
}

// Client is a remote console on one connection. Any number of sessions can share it. Only one call may run at a time, on the
// Client or on its sessions. Close is the exception: it ends a running call with net.ErrClosed.
type Client struct {
	// Wait is how long a call waits for an answer. New sets it to 10 seconds.
	Wait time.Duration
	// Fence makes each call send a ping after its datagram and wait for the pong, so that silence needs no waiting time. The
	// server must answer in the order in which it receives. If no pong comes, the call ends after Wait.
	//
	// Do not use a fence with a closed port: the refusal of the ping may come after the call, and then fails the next one.
	Fence bool
	// Prompt makes a call with a fence end at the answer and not wait for the pong. It is for a server that goes down as it
	// answers. A second answer then goes unnoticed.
	Prompt bool
	// LUN is the logical unit that commands are sent to.
	LUN uint8
	// Outgoing, if set, gets each datagram that a call is about to send, and returns the datagrams to send in its place: none,
	// one or several. It does not get the ping of a fence or what the test gives to Send.
	Outgoing func(datagram []byte) [][]byte
	// Incoming, if set, gets each datagram that a call receives, unchanged.
	Incoming func(datagram []byte)

	conn  net.Conn
	clock clock.Clock
	seed  []byte
	drawn uint64
	tags  uint8

	came   chan arrival
	kept   [][]byte        // datagrams that came before the running call, and that no call has taken yet
	sol    map[uint32]*SOL // the active serial over LAN of each session, by the console's session id
	closed context.Context
	end    context.CancelFunc
	ended  chan struct{}
}

// arrival is the result of one read: a datagram or an error.
type arrival struct {
	datagram []byte
	err      error
}

// New returns a console on conn. From then on conn belongs to the Client, and Client.Close closes it. Each Read and Write of
// conn must carry one datagram, as on a connected UDP socket or a net.Pipe. A nil clk is the real clock.
func New(conn net.Conn, clk clock.Clock, seed []byte) *Client {
	if clk == nil {
		clk = clock.Real()
	}
	// Without the buffer, a client and a server on a net.Pipe could each wait for the other to read.
	c := &Client{Wait: 10 * time.Second, conn: conn, clock: clk, seed: slices.Clone(seed), came: make(chan arrival, 64),
		ended: make(chan struct{}), sol: map[uint32]*SOL{}}
	c.closed, c.end = context.WithCancel(context.Background())
	c.tags = c.draw()[0]
	go c.read()
	return c
}

// Close closes the connection, and returns when the Client no longer reads from it. It does not close the sessions: the server
// still has them.
func (c *Client) Close() error {
	c.end()
	err := c.conn.Close()
	<-c.ended
	return err
}

// read passes on what comes, until Close. It goes on after an error: a UDP socket reports a closed port as a read error, and
// the next datagram may still be answered.
func (c *Client) read() {
	defer close(c.ended)
	b := make([]byte, 1<<16)
	for {
		n, err := c.conn.Read(b)
		if c.closed.Err() != nil {
			return
		}
		a := arrival{err: err}
		if err == nil {
			a.datagram = slices.Clone(b[:n])
		}
		select {
		case c.came <- a:
		case <-c.closed.Done():
			return
		}
	}
}

// draw returns the next 16 bytes made from the seed.
func (c *Client) draw() [16]byte {
	c.drawn++
	m := hmac.New(sha256.New, c.seed)
	m.Write(binary.BigEndian.AppendUint64(nil, c.drawn))
	return [16]byte(m.Sum(nil))
}

// tag returns the next message tag. It is never FFh, since a ping with that tag gets no answer.
func (c *Client) tag() uint8 {
	c.tags = (c.tags + 1) % 0xff
	return c.tags
}

// Send sends the bytes unchanged. They need not be a valid datagram.
func (c *Client) Send(datagram []byte) error {
	_, err := c.conn.Write(datagram)
	return err
}

// write is Send for a datagram of a call: it gives up when ctx ends.
func (c *Client) write(ctx context.Context, datagram []byte) error {
	expired := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(expired)
		_ = c.conn.SetWriteDeadline(time.Unix(1, 0))
	})
	err := c.Send(datagram)
	if !stop() {
		<-expired
		_ = c.conn.SetWriteDeadline(time.Time{})
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return ctx.Err()
	}
	return err
}

// Receive returns the next datagram, unchanged.
func (c *Client) Receive(ctx context.Context) ([]byte, error) {
	w := wait{timer: c.clock.NewTimer(c.Wait)}
	defer w.timer.Stop()
	return c.next(ctx, &w)
}

// wait is the time that a call has for its answer. over is set once that time has passed.
type wait struct {
	timer clock.Timer
	over  bool
}

// next returns the next datagram. Once the wait is over it returns only what has come already, and ErrSilent after that.
func (c *Client) next(ctx context.Context, w *wait) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(c.kept) > 0 {
		b := c.kept[0]
		c.kept = c.kept[1:]
		return c.taken(b), nil
	}
	if !w.over {
		select {
		case a := <-c.came:
			return c.taken(a.datagram), a.err
		case <-w.timer.C():
			w.over = true
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.closed.Done():
			return nil, net.ErrClosed
		}
	}
	select {
	case a := <-c.came:
		return c.taken(a.datagram), a.err
	default:
		return nil, ErrSilent
	}
}

// taken shows a datagram to Incoming and returns it.
func (c *Client) taken(datagram []byte) []byte {
	if c.Incoming != nil && datagram != nil {
		c.Incoming(datagram)
	}
	return datagram
}

// keep stores the datagrams that came before this call, for next to return first. Read errors are dropped: they belong to
// datagrams that earlier calls sent.
func (c *Client) keep() {
	for {
		select {
		case a := <-c.came:
			if a.err == nil {
				c.kept = append(c.kept, a.datagram)
			}
		default:
			return
		}
	}
}

// transmit sends a datagram that a call made, or what Outgoing puts in its place.
func (c *Client) transmit(ctx context.Context, datagram []byte) error {
	out := [][]byte{datagram}
	if c.Outgoing != nil {
		out = c.Outgoing(datagram)
	}
	for _, b := range out {
		if err := c.write(ctx, b); err != nil {
			return err
		}
	}
	return nil
}

// ping sends the ping of a fence and returns its tag. Outgoing does not see it.
func (c *Client) ping(ctx context.Context) (uint8, error) {
	tag := c.tag()
	b, err := rmcp.Encode(rmcp.Ping{Tag: tag})
	if err != nil {
		return 0, err
	}
	return tag, c.write(ctx, b)
}

// exchange sends a request and calls take with each datagram that comes. take returns true for the answer, with an error if the
// server refused the request. For any other datagram it returns false, with an error if the datagram is wrong.
//
//   - The answer ends the exchange, with the error that take returned.
//   - A wrong datagram ends the exchange, with its error. So does one that cannot be decoded.
//   - A datagram that belongs to nothing is passed over. Only if no answer comes after it, the result is ErrAnswer.
//   - Packets of serial over LAN are kept for SOL.Next. They count neither as an answer nor as noise.
//   - If nothing comes in time, the result is ErrSilent.
//
// With a fence, an answer or a wrong datagram does not end the exchange, but the pong does. A second answer makes the result
// ErrAnswer, and of several wrong datagrams the first gives the result. With Prompt the exchange ends as without a fence.
func (c *Client) exchange(ctx context.Context, request []byte, take func(rmcp.Datagram) (bool, error)) error {
	c.keep()
	// The timer starts before anything is sent, so that a test can advance the clock as soon as the server has the request.
	w := wait{timer: c.clock.NewTimer(c.Wait)}
	defer w.timer.Stop()
	if err := c.transmit(ctx, request); err != nil {
		return err
	}
	var fence uint8
	if c.Fence {
		var err error
		if fence, err = c.ping(ctx); err != nil {
			return err
		}
	}
	verdict, answered, wrong := ErrSilent, false, false
	for {
		b, err := c.next(ctx, &w)
		if errors.Is(err, ErrSilent) {
			return verdict
		}
		if err != nil {
			return err
		}
		d, err := rmcp.Decode(b, len(b))
		if p, ok := d.(rmcp.Pong); ok && c.Fence {
			if p.Tag == fence {
				return verdict
			}
			if c.Prompt { // the pong of an earlier call, which did not wait for it
				continue
			}
		}
		answers, serial := false, false
		if err == nil {
			serial, err = c.aside(d)
		}
		if serial && err == nil {
			continue
		}
		if err == nil {
			answers, err = take(d)
		}
		switch {
		case wrong:
		case answers && answered:
			verdict, wrong = ErrAnswer, true
		case answers:
			verdict, answered = err, true
		case err != nil:
			verdict, wrong = err, true
		case !answered:
			verdict = ErrAnswer
		}
		if (answered || wrong) && (!c.Fence || c.Prompt) {
			return verdict
		}
	}
}

// Ping sends an ASF Presence Ping and returns the Pong with the same tag.
func (c *Client) Ping(ctx context.Context) (rmcp.Pong, error) {
	ping := rmcp.Ping{Tag: c.tag()}
	b, err := rmcp.Encode(ping)
	if err != nil {
		return rmcp.Pong{}, err
	}
	var pong rmcp.Pong
	err = c.exchange(ctx, b, func(d rmcp.Datagram) (bool, error) {
		p, ok := d.(rmcp.Pong)
		if !ok || p.Tag != ping.Tag {
			return false, nil
		}
		pong = p
		return true, nil
	})
	return pong, err
}

// The addresses of the managed system and of a remote console in a message.
const (
	systemAddress  = 0x20
	consoleAddress = 0x81
)

// command sends a request and returns its response. seal puts the request into a datagram. open takes the message out of a
// datagram, and returns nil if the datagram is of another kind or belongs to another session.
func (c *Client) command(ctx context.Context, netFn, command uint8, data []byte, seal func([]byte) ([]byte, error),
	open func(rmcp.Datagram) ([]byte, error)) (rmcp.Message, error) {
	m := rmcp.Message{To: systemAddress, ToLUN: c.LUN, From: consoleAddress, NetFn: netFn, Sequence: c.tag() & 0x3f,
		Command: command, Data: data}
	request, err := m.MarshalBinary()
	if err != nil {
		return rmcp.Message{}, err
	}
	sealed, err := seal(request)
	if err != nil {
		return rmcp.Message{}, err
	}
	var response rmcp.Message
	err = c.exchange(ctx, sealed, func(d rmcp.Datagram) (bool, error) {
		b, err := open(d)
		if b == nil || err != nil {
			return false, err
		}
		r, err := rmcp.ParseMessage(b)
		if err != nil {
			return false, err
		}
		// The addresses are not checked, since some servers answer with addresses of their own.
		if r.NetFn != m.NetFn|1 || r.Sequence != m.Sequence || r.Command != m.Command {
			return false, nil
		}
		response = r
		if r.Completion != 0 {
			return true, CompletionError(r.Completion)
		}
		return true, nil
	})
	return response, err
}

// Command runs a command outside a session, in RMCP+ framing. If the completion code is not zero, it returns the response and a
// CompletionError. It does not check the addresses in the response. The same holds for all commands of this package.
func (c *Client) Command(ctx context.Context, netFn, command uint8, data ...byte) (rmcp.Message, error) {
	return c.command(ctx, netFn, command, data,
		func(b []byte) ([]byte, error) { return rmcp.Encode(rmcp.Packet{Payload: b}) },
		func(d rmcp.Datagram) ([]byte, error) {
			if p, ok := d.(rmcp.Packet); ok && p.SessionID == 0 && p.Type == rmcp.PayloadIPMI {
				return p.Payload, nil
			}
			return nil, nil
		})
}

// LegacyCommand is Command in the framing of IPMI 1.5.
func (c *Client) LegacyCommand(ctx context.Context, netFn, command uint8, data ...byte) (rmcp.Message, error) {
	return c.command(ctx, netFn, command, data,
		func(b []byte) ([]byte, error) { return rmcp.Encode(rmcp.Legacy{Payload: b}) },
		func(d rmcp.Datagram) ([]byte, error) {
			l, _ := d.(rmcp.Legacy)
			return l.Payload, nil
		})
}

// The commands that this package sends, all of the application network function.
const (
	netFnApp                   = 0x06
	getChannelAuthCapabilities = 0x38
	setSessionPrivilegeLevel   = 0x3b
	closeSession               = 0x3c
	getChannelCipherSuites     = 0x54

	thisChannel = 0x0e // stands for the channel on which the request arrives
)

// Capabilities sends Get Channel Authentication Capabilities for a privilege level, and returns the data of the response. It
// uses the framing of IPMI 1.5, as a console does that does not know yet whether the server speaks RMCP+, and asks for the
// RMCP+ data.
func (c *Client) Capabilities(ctx context.Context, level rmcp.Privilege) ([]byte, error) {
	m, err := c.LegacyCommand(ctx, netFnApp, getChannelAuthCapabilities, 0x80|thisChannel, byte(level))
	return m.Data, err
}

// CipherSuites returns the cipher suite records of the channel. It sends Get Channel Cipher Suites until it has them all.
func (c *Client) CipherSuites(ctx context.Context) ([]byte, error) {
	const most, lists = 16, 64 // record bytes in an answer, and answers
	var records []byte
	for i := range byte(lists) {
		m, err := c.Command(ctx, netFnApp, getChannelCipherSuites, thisChannel, rmcp.PayloadIPMI, 0x80|i)
		if err != nil {
			return nil, err
		}
		b := m.Data
		if len(b) == 0 || len(b) > 1+most {
			return nil, ErrAnswer
		}
		records = append(records, b[1:]...)
		if len(b) < 1+most {
			break
		}
	}
	return records, nil
}
