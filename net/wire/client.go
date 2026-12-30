// SPDX-License-Identifier: BSD-3-Clause

package wire

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/sineferro/libhootl/clock"
)

var (
	// ErrTimeout says that a request and its answer took longer than the timeout.
	ErrTimeout = errors.New("wire: exchange timed out")
	// ErrHandshake is wrapped by the error of a TLS handshake that failed.
	ErrHandshake = errors.New("wire: TLS handshake failed")
)

// The limits of a Client that sets none.
const (
	defaultTimeout = time.Minute
	defaultMaxBody = 64 << 20
)

// Timing says how long the steps of an exchange took on the client's clock. FirstByte is the time from the start of writing the
// request to the first byte of the answer. Connect and TLS are zero if the connection was reused.
type Timing struct {
	Connect, TLS, FirstByte, Total time.Duration
}

// Exchange says how a request was sent and answered. If the request was sent twice, Reused, Answered, Written and Timing describe
// the second attempt, but Timing.Total covers both.
type Exchange struct {
	Timing Timing
	// Reused says that the request used the connection of an earlier exchange.
	Reused bool
	// Answered says that at least one byte of an answer came.
	Answered bool
	// Sent says that at least a part of the request may have been written. Resent says that this happened twice: see Client.Do.
	Sent, Resent bool
	// Written says that the whole request was written. It is false although there is an answer if the server answered early, and
	// Do therefore did not write the rest: see Client.Do.
	Written bool
	// Trailers are the headers that came after a chunked body. They are not among the headers of the answer. If the exchange
	// failed, some may be missing.
	Trailers []Header
	// Head is the first part of the answer's head, if the exchange failed after the status line and before the end of the head.
	// Otherwise it is nil.
	Head *Response
}

// Client sends requests to one address, one at a time. It keeps its connection open between requests if the peer allows it.
// Several goroutines must not use a Client at once.
type Client struct {
	Addr string // host:port, passed to Dial unchanged
	// Dial opens a connection, nil for a plain net.Dialer.
	Dial    func(ctx context.Context, network, addr string) (net.Conn, error)
	TLS     *tls.Config   // nil for plain HTTP
	Clock   clock.Clock   // nil for the real one
	Timeout time.Duration // for a request and its answer, measured by Clock, zero for a minute
	MaxBody int64         // the most bytes that the body of an answer may have, zero for 64 MiB

	conn net.Conn
	br   *bufio.Reader
}

func (c *Client) clock() clock.Clock {
	if c.Clock == nil {
		return clock.Real()
	}
	return c.Clock
}

func (c *Client) timeout() time.Duration { return cmp.Or(c.Timeout, defaultTimeout) }

// Do sends r and reads the head of the answer. It then calls sink with the head and a reader for the body. If sink is nil, Do
// reads the body and drops it. If r is not a valid request, Do sends nothing and the error wraps ErrInvalid.
//
// Do returns the head of the answer if it was read completely, even with an error. Its Body is always empty, because sink gets
// the body.
//
// The reader returns io.EOF only where the body really ends. If the body is cut short or malformed, the reader returns that
// error. If the body has more than MaxBody bytes, the error wraps bounded.ErrTooLong. Do returns the error of sink. If sink
// returns nil although the reader failed, Do returns the reader's error.
//
// Do ends the exchange and closes the connection when ctx ends or the timeout passes. Then the error is the one of ctx, or
// ErrTimeout. The timeout is c.Timeout. If r.Timeout is set, it applies from the moment Do starts to write the request.
//
// # Early answers
//
// A server may answer before it has read the whole request, for example to refuse a large upload. Do reads the answer while it
// writes, and calls sink at once. What happens to the rest of the request depends on the status:
//   - With a status of 200 to 299, the server may still be reading. If sink has read the body to its end, Do goes on writing
//     until the whole request is written, the server closes the connection, or the timeout passes. In the last case, Do returns
//     the head and ErrTimeout.
//   - With any other status, or if sink has not read the body to its end, Do stops writing when sink has returned.
//
// Exchange.Written says whether the whole request was written. An answer can still be lost: if a server closes a connection
// without reading everything that it was sent, its system may reset the connection, and a reset may destroy an answer that the
// client has not read yet.
//
// # Connections
//
// Do keeps the connection for the next request only if the whole request was written, sink has read the body to its end, and the
// peer neither closes the connection nor sends anything more.
//
// The peer may close a kept connection at any time, so Do checks it before it reuses it, and opens a new one if necessary. A
// reused connection may still fail before any byte of an answer has come. Or its first line may be no status line, because an
// earlier answer was longer than it said, and its rest comes only now. In both cases, the server may or may not have acted on the
// request. Do sends r once more, on a new connection, if its method is GET, HEAD, OPTIONS, PUT or DELETE, because repeating those
// does no harm. It does the same for any other method if r.Resend is set. In all other cases, a request is sent only once.
//
// So a request on a new connection is never sent twice. To make sure of that for a GET, call Close before Do.
func (c *Client) Do(ctx context.Context, r *Request, sink func(*Response, io.Reader) error) (*Response, Exchange, error) {
	if err := ctx.Err(); err != nil {
		return nil, Exchange{}, err // a kept connection would send the request without looking at ctx
	}
	msg, err := requestHead(r)
	if err != nil {
		return nil, Exchange{}, err
	}
	msg = append(msg, r.Body...)
	if sink == nil {
		sink = drop
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	start := c.clock().Now()
	expire := func() { cancel(ErrTimeout) }
	timer := c.clock().AfterFunc(c.timeout(), expire)
	defer func() { timer.Stop() }()
	// The timeout of a request starts when it is written. Until then the client's timeout runs, also while a second connection
	// is opened.
	rearm := func(d time.Duration) func() {
		return func() {
			if r.Timeout > 0 && timer.Stop() {
				timer = c.clock().AfterFunc(d, expire)
			}
		}
	}
	writing, redialling := rearm(r.Timeout), rearm(c.timeout())
	keep := false
	defer func() {
		if !keep { // also if sink panics
			_ = c.Close()
		}
	}()
	if c.conn != nil && !c.alive() {
		_ = c.Close()
	}
	var ex Exchange
	resp, whole, err := c.try(ctx, r, msg, writing, sink, &ex)
	if err != nil && mayResend(ctx, r, &ex, err) {
		_ = c.Close()
		redialling()
		resp, whole, err = c.try(ctx, r, msg, writing, sink, &ex)
	}
	// An answer that comes after ctx has ended does not count. That can happen with TLS, which announces the close to the peer
	// first, so the peer may still answer.
	if cause := context.Cause(ctx); cause != nil {
		whole, err = false, cause
	}
	keep = whole
	ex.Timing.Total = c.clock().Now().Sub(start)
	return resp, ex, err
}

func drop(_ *Response, body io.Reader) error {
	_, err := io.Copy(io.Discard, body)
	return err
}

// mayResend reports whether r may be sent again after an attempt that failed with err, as ex says.
func mayResend(ctx context.Context, r *Request, ex *Exchange, err error) bool {
	if !ex.Reused || ex.Answered && !errors.Is(err, errNoStatusLine) || ctx.Err() != nil {
		return false
	}
	switch r.Method {
	case "GET", "HEAD", "OPTIONS", "PUT", "DELETE":
		return true
	}
	return r.Resend
}

// try sends msg, which is r, and passes the answer to sink. It opens a connection if none is open. It calls writing just before
// the write. keep reports whether the connection can be used again.
func (c *Client) try(ctx context.Context, r *Request, msg []byte, writing func(), sink func(*Response, io.Reader) error,
	ex *Exchange) (resp *Response, keep bool, err error) {
	ex.Reused, ex.Answered, ex.Written, ex.Timing = c.conn != nil, false, false, Timing{}
	if !ex.Reused {
		if err := c.open(ctx, ex); err != nil {
			return nil, false, err
		}
	}
	defer closeAtEnd(ctx, c.conn)()
	ex.Sent, ex.Resent = true, ex.Sent
	writing()
	start := c.clock().Now()
	up := write(c.conn, msg)
	defer func() { _ = up.stop() }() // if sink panics
	if _, err = c.br.Peek(1); err != nil {
		werr := up.stop()
		ex.Written = werr == nil
		if werr != nil && !errors.Is(werr, os.ErrDeadlineExceeded) {
			return nil, false, werr // the write failed first
		}
		return nil, false, unexpected(err)
	}
	ex.Answered = true
	ex.Timing.FirstByte = c.clock().Now().Sub(start)
	in, err := readResponse(c.br, io.Discard, r.Method)
	if err != nil {
		ex.Written, ex.Head = up.stop() == nil, in.Head
		return nil, false, err
	}
	body := &capped{r: in.Body, most: cmp.Or(c.MaxBody, defaultMaxBody)}
	err = sink(in.Head, body)
	ex.Trailers = in.Trailers()
	if err == nil && body.err != io.EOF {
		err = body.err // sink did not return it
	}
	whole := err == nil && body.err == io.EOF
	if whole && in.Head.Status/100 == 2 {
		<-up.done
	}
	ex.Written = up.stop() == nil
	return in.Head, whole && ex.Written && !in.Close && c.br.Buffered() == 0, err
}

// closeAtEnd closes conn when ctx ends, to end the reads and writes on it. The caller calls stop when it is done with conn. No
// goroutine is left then.
func closeAtEnd(ctx context.Context, conn net.Conn) (stop func()) {
	closed := make(chan struct{})
	cancel := context.AfterFunc(ctx, func() {
		defer close(closed)
		cut(conn)
	})
	return func() {
		if !cancel() {
			<-closed
		}
	}
}

// cut closes conn at once. A tls.Conn would first tell its peer, and wait up to 5 seconds for a peer that does not read.
func cut(conn net.Conn) {
	if tc, ok := conn.(*tls.Conn); ok {
		conn = tc.NetConn()
	}
	_ = conn.Close()
}

// upload is a request that a goroutine writes while its answer is read.
type upload struct {
	conn net.Conn
	done chan struct{}
	err  error // read it only after done is closed
}

func write(conn net.Conn, msg []byte) *upload {
	u := &upload{conn: conn, done: make(chan struct{})}
	go func() {
		defer close(u.done)
		_, u.err = conn.Write(msg)
	}()
	return u
}

// stop ends the write if it still waits for the peer, and returns its error. The error is nil if the whole request was written.
// Otherwise, stop closes the connection, which is of no more use. No goroutine is left then.
//
// A deadline does not disturb a write whose last byte the system has taken. So if the peer has read the whole request, the error
// is always nil, even if the goroutine has not noticed yet.
func (u *upload) stop() error {
	select {
	case <-u.done:
	default:
		if u.conn.SetWriteDeadline(time.Unix(1, 0)) != nil {
			cut(u.conn)
		}
		<-u.done
		_ = u.conn.SetWriteDeadline(time.Time{}) // it fails only on a closed connection
	}
	if u.err != nil {
		cut(u.conn)
	}
	return u.err
}

func (c *Client) open(ctx context.Context, ex *Exchange) error {
	dial := c.Dial
	if dial == nil {
		dial = new(net.Dialer).DialContext
	}
	t := c.clock().Now()
	conn, err := dial(ctx, "tcp", c.Addr)
	if err != nil {
		return err
	}
	ex.Timing.Connect = c.clock().Now().Sub(t)
	if c.TLS != nil {
		t = c.clock().Now()
		tc := tls.Client(conn, c.TLS)
		conn = tc
		if err := tc.HandshakeContext(ctx); err != nil {
			return errors.Join(fmt.Errorf("%w: %w", ErrHandshake, err), tc.NetConn().Close())
		}
		ex.Timing.TLS = c.clock().Now().Sub(t)
	}
	c.conn, c.br = conn, bufio.NewReader(conn)
	return nil
}

// alive reports whether the kept connection is still usable, as far as it can tell without waiting. The peer sends nothing
// unasked, so anything that has arrived is a reason to close it: the end of the stream, a reset, a TLS alert, or bytes after the
// end of the last answer. A connection that has no socket counts as alive.
func (c *Client) alive() bool {
	raw := c.conn
	if tc, ok := raw.(*tls.Conn); ok {
		// The TLS layer may already have read more than the last answer from the socket. A read whose deadline has passed returns
		// such data, and does not wait for more.
		if tc.SetReadDeadline(time.Unix(1, 0)) != nil {
			return false
		}
		if _, err := c.br.Peek(1); !errors.Is(err, os.ErrDeadlineExceeded) || tc.SetReadDeadline(time.Time{}) != nil {
			return false
		}
		raw = tc.NetConn()
	}
	sc, ok := raw.(syscall.Conn)
	if !ok {
		return true
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return false
	}
	var peek error
	if err := rc.Control(func(fd uintptr) {
		_, _, peek = syscall.Recvfrom(int(fd), make([]byte, 1), syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
	}); err != nil {
		return false
	}
	return errors.Is(peek, syscall.EAGAIN)
}

// Close closes the connection if one is open. The Client can be used again.
func (c *Client) Close() error {
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn, c.br = nil, nil
	return err
}
