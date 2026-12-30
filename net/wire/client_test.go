// SPDX-License-Identifier: BSD-3-Clause

package wire

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/files/bounded"
	"github.com/sineferro/libhootl/net/tlscert"
)

var epoch = time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)

const failsafe = 5 * time.Second

// peer is the server that a client under test talks to. It listens on the loopback address, and the test itself reads and writes
// its connections.
type peer struct {
	ln    net.Listener
	conns chan net.Conn
}

func newPeer(t *testing.T, tlsConf *tls.Config) *peer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if tlsConf != nil {
		ln = tls.NewListener(ln, tlsConf)
	}
	p := &peer{ln: ln, conns: make(chan net.Conn, 4)}
	t.Cleanup(func() {
		ln.Close()
		for c := range p.conns {
			c.Close()
		}
	})
	go func() {
		defer close(p.conns)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.conns <- c
		}
	}()
	return p
}

// next waits for the next connection of the client and returns it. If the exchange ends first, the test fails.
func (p *peer) next(t *testing.T, done <-chan outcome) (net.Conn, *bufio.Reader) {
	t.Helper()
	select {
	case c := <-p.conns:
		if err := c.SetDeadline(time.Now().Add(failsafe)); err != nil {
			t.Fatal(err)
		}
		return c, bufio.NewReader(c)
	case o := <-done:
		t.Fatalf("Do returned before reaching the peer: %+v, %v", o.resp, o.err)
	case <-time.After(failsafe):
		t.Fatal("no connection reached the peer")
	}
	return nil, nil
}

func (p *peer) noMore(t *testing.T) {
	t.Helper()
	select {
	case c := <-p.conns:
		t.Fatalf("a second connection, from %v, reached the peer", c.RemoteAddr())
	default:
	}
}

func receive(t *testing.T, br *bufio.Reader) *IncomingRequest {
	t.Helper()
	r, err := ReadRequest(br)
	if err != nil {
		t.Fatalf("the peer read: %v", err)
	}
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		t.Fatal(err)
	}
	return r
}

func peerSends(t *testing.T, c net.Conn, raw string) {
	t.Helper()
	if _, err := io.WriteString(c, raw); err != nil {
		t.Fatalf("the peer wrote: %v", err)
	}
}

const plainOK = "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}"

// connectIn returns a Dial that moves the clock on by d.
func connectIn(clk *clock.Driven, d time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		clk.Advance(d)
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
}

// stall moves the clock on during a read of the client. If a test sets it before the peer answers, the time passes after the
// client has written its request and before it sees the first byte of the answer.
type stall struct {
	clk *clock.Driven
	d   atomic.Int64
}

func (s *stall) dial(connect time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := connectIn(s.clk, connect)(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return stalledConn{c, s}, nil
	}
}

func (s *stall) set(d time.Duration) { s.d.Store(int64(d)) }

type stalledConn struct {
	net.Conn
	s *stall
}

func (c stalledConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if d := c.s.d.Swap(0); d != 0 {
		c.s.clk.Advance(time.Duration(d))
	}
	return n, err
}

// readSignal closes the channel read when the client has read want bytes in all.
type readSignal struct {
	want int
	n    atomic.Int64
	read chan struct{}
}

func (r *readSignal) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
	return readCounted{c, r}, err
}

type readCounted struct {
	net.Conn
	r *readSignal
}

func (c readCounted) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if before := c.r.n.Add(int64(n)) - int64(n); before < int64(c.r.want) && before+int64(n) >= int64(c.r.want) {
		close(c.r.read)
	}
	return n, err
}

// untilReadable waits until conn has something to read, which may be the end of the stream. It does not read it.
func untilReadable(t *testing.T, conn net.Conn) {
	t.Helper()
	rc, err := conn.(syscall.Conn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(failsafe)); err != nil {
		t.Fatal(err)
	}
	err = rc.Read(func(fd uintptr) bool {
		_, _, err := syscall.Recvfrom(int(fd), make([]byte, 1), syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
		return !errors.Is(err, syscall.EAGAIN)
	})
	if err == nil {
		err = conn.SetReadDeadline(time.Time{})
	}
	if err != nil {
		t.Fatalf("the close never reached the client: %v", err)
	}
}

// gather is a connection that keeps what is written to it while on is set. The test then sends all of it in one write.
type gather struct {
	net.Conn
	on   bool
	held []byte
}

func (g *gather) Write(b []byte) (int, error) {
	if !g.on {
		return g.Conn.Write(b)
	}
	g.held = append(g.held, b...)
	return len(b), nil
}

// closeAfterRead is a connection whose Close waits until something was read from it.
type closeAfterRead struct {
	net.Conn
	read chan struct{}
	once sync.Once
}

func (c *closeAfterRead) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.once.Do(func() { close(c.read) })
	}
	return n, err
}

func (c *closeAfterRead) Close() error {
	select {
	case <-c.read:
	case <-time.After(failsafe):
	}
	return c.Conn.Close()
}

// writeSignal is a connection that closes the channel writing at its first Write.
type writeSignal struct {
	net.Conn
	writing chan struct{}
}

func (c writeSignal) Write(b []byte) (int, error) {
	select {
	case <-c.writing:
	default:
		close(c.writing)
	}
	return c.Conn.Write(b)
}

func newClient(p *peer, clk *clock.Driven) *Client {
	return &Client{Addr: p.ln.Addr().String(), Dial: connectIn(clk, 0), Clock: clk, Timeout: time.Hour, MaxBody: 1 << 20}
}

type outcome struct {
	resp *Response
	body []byte
	ex   Exchange
	err  error
}

// inBackground calls c.Do in a goroutine, so that a Do that never returns cannot hang the test. The sink keeps the whole body.
func inBackground(ctx context.Context, c *Client, r *Request) <-chan outcome {
	return withSink(ctx, c, r, func(_ *Response, body io.Reader, kept *bytes.Buffer) error {
		_, err := kept.ReadFrom(body)
		return err
	})
}

func withSink(ctx context.Context, c *Client, r *Request, sink func(*Response, io.Reader, *bytes.Buffer) error) <-chan outcome {
	done := make(chan outcome, 1)
	go func() {
		var kept bytes.Buffer
		resp, ex, err := c.Do(ctx, r, func(resp *Response, body io.Reader) error { return sink(resp, body, &kept) })
		done <- outcome{resp, kept.Bytes(), ex, err}
	}()
	return done
}

func await(t *testing.T, done <-chan outcome) outcome {
	t.Helper()
	select {
	case o := <-done:
		return o
	case <-time.After(failsafe):
		t.Fatal("Do did not return")
	}
	return outcome{}
}

func getOf(target string) *Request {
	return &Request{Method: "GET", Target: target, Proto: "HTTP/1.1", Headers: []Header{{Name: "Host", Value: "peer"}}}
}

// rig returns a peer, a driven clock and a client of the peer that uses the clock.
func rig(t *testing.T) (*peer, *clock.Driven, *Client) {
	t.Helper()
	p, clk := newPeer(t, nil), clock.NewDriven(epoch)
	return p, clk, newClient(p, clk)
}

// answered sends r through c, which has to open a new connection, and has the peer send answer. It returns the outcome and the
// connection, which the test can use for the next exchange.
func answered(t *testing.T, p *peer, c *Client, r *Request, answer string) (outcome, net.Conn, *bufio.Reader) {
	t.Helper()
	done := inBackground(t.Context(), c, r)
	conn, br := p.next(t, done)
	receive(t, br)
	peerSends(t, conn, answer)
	return await(t, done), conn, br
}

// answeredOn sends r through c on conn, which c has kept, and has the peer send answer.
func answeredOn(t *testing.T, c *Client, conn net.Conn, br *bufio.Reader, r *Request, answer string) outcome {
	t.Helper()
	done := inBackground(t.Context(), c, r)
	receive(t, br)
	peerSends(t, conn, answer)
	return await(t, done)
}

// armed waits until the client has started the timer of its timeout.
func armed(t *testing.T, clk *clock.Driven) {
	t.Helper()
	if err := clk.BlockUntil(1, failsafe); err != nil {
		t.Fatalf("no timer armed for the timeout: %v", err)
	}
}

// A client without a clock, a timeout and a limit for bodies uses the real clock, a minute and 64 MiB.
func TestClientUnset(t *testing.T) {
	t.Run("an exchange that is answered", func(t *testing.T) {
		p, _, c := rig(t)
		c.Clock, c.Timeout, c.MaxBody = nil, 0, 0
		if o, _, _ := answered(t, p, c, getOf("/things/v1/"), plainOK); o.err != nil || len(o.body) == 0 {
			t.Fatalf("Do = %d bytes, %v; want the body", len(o.body), o.err)
		}
	})
	t.Run("an exchange that is not times out after a minute", func(t *testing.T) {
		p, clk, c := rig(t)
		c.Timeout = 0
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		_, br := p.next(t, done)
		receive(t, br)
		armed(t, clk)
		clk.Advance(time.Minute - 1)
		if clk.Waiters() != 1 {
			t.Fatal("it timed out before a minute")
		}
		clk.Advance(1)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) {
			t.Fatalf("Do = %v, want ErrTimeout", o.err)
		}
	})
	t.Run("a body is cut at 64 MiB", func(t *testing.T) {
		p, _, c := rig(t)
		c.MaxBody = 0
		var n int64
		done := withSink(t.Context(), c, getOf("/things/v1/"), func(_ *Response, body io.Reader, _ *bytes.Buffer) (err error) {
			n, err = io.Copy(io.Discard, body)
			return err
		})
		conn, br := p.next(t, done)
		receive(t, br)
		go func() {
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
			_, _ = io.Copy(conn, zeros{})
		}()
		if o := await(t, done); !errors.Is(o.err, bounded.ErrTooLong) ||
			!strings.Contains(o.err.Error(), "67108864 bytes") || n != 64<<20 {
			t.Fatalf("Do read %d bytes, %v; want 64 MiB and bounded.ErrTooLong", n, o.err)
		}
	})
}

// zeros is a reader that never ends.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestClient(t *testing.T) {
	t.Run("sends the request as given and reads the response", func(t *testing.T) {
		p, _, c := rig(t)
		done := inBackground(t.Context(), c, &Request{Method: "GET", Target: "/things/v1/?$select=Id", Proto: "HTTP/1.1",
			Headers: []Header{{Name: "Host", Value: "peer"}, {Name: "x-auth-token", Value: "t"}}})
		conn, br := p.next(t, done)
		got := receive(t, br)
		wantHeaders := []Header{{Name: "Host", Value: "peer", Raw: "Host: peer"},
			{Name: "x-auth-token", Value: "t", Raw: "x-auth-token: t"}}
		if got.Method != "GET" || got.Target != "/things/v1/?$select=Id" || !reflect.DeepEqual(got.Headers, wantHeaders) {
			t.Fatalf("the peer read %s %s %q", got.Method, got.Target, got.Headers)
		}
		peerSends(t, conn, "HTTP/1.1 200 OK\r\nAllow: GET\r\nallow: PATCH\r\nContent-Length: 2\r\n\r\n{}")
		o := await(t, done)
		if o.err != nil || o.resp.Status != 200 || string(o.body) != "{}" || len(o.resp.Headers) != 3 || o.ex.Reused {
			t.Fatalf("Do = %+v, %+v, %v; want the 200, its three headers and a new connection", o.resp, o.ex, o.err)
		}
	})

	t.Run("without a Dial it dials TCP, and without a sink it drops the body", func(t *testing.T) {
		p, _, c := rig(t)
		c.Dial = nil
		done := make(chan outcome, 1)
		go func() {
			resp, ex, err := c.Do(t.Context(), getOf("/things/v1/"), nil)
			done <- outcome{resp: resp, ex: ex, err: err}
		}()
		conn, br := p.next(t, done)
		receive(t, br)
		peerSends(t, conn, plainOK)
		if o := await(t, done); o.err != nil || o.resp.Status != 200 || len(o.resp.Body) != 0 {
			t.Fatalf("Do = %+v, %v; want the head alone", o.resp, o.err)
		}
		if o := answeredOn(t, c, conn, br, getOf("/things/v1/Systems"), plainOK); o.err != nil || !o.ex.Reused {
			t.Fatalf("Do = %+v, %v; want the connection reused, as the body was read", o.ex, o.err)
		}
	})

	t.Run("status 101 ends the exchange and the connection", func(t *testing.T) {
		p, _, c := rig(t)
		o, _, br := answered(t, p, c, getOf("/things/v1/"), "HTTP/1.1 101 Switching Protocols\r\nUpgrade: x\r\n\r\n")
		if o.err != nil || o.resp.Status != 101 || len(o.body) != 0 {
			t.Fatalf("Do = %+v, %q, %v; want the 101", o.resp, o.body, o.err)
		}
		closedByClient(t, br)
	})

	t.Run("sends the bytes of the head and the body, and nothing else", func(t *testing.T) {
		near, far := net.Pipe()
		t.Cleanup(func() { far.Close() })
		c := &Client{Addr: "peer:80", Clock: clock.NewDriven(epoch),
			Dial: func(context.Context, string, string) (net.Conn, error) { return near, nil }}
		done := inBackground(t.Context(), c, &Request{Method: "POST", Target: "/a", Body: []byte("{\r\n}\x00"),
			Headers: []Header{{Name: "content-LENGTH", Value: "5"}, {Raw: "X-Raw:\t kept  "}}})
		want := "POST /a HTTP/1.1\r\ncontent-LENGTH: 5\r\nX-Raw:\t kept  \r\n\r\n{\r\n}\x00"
		got := make([]byte, len(want))
		if err := far.SetDeadline(time.Now().Add(failsafe)); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(far, got); err != nil || string(got) != want {
			t.Fatalf("the peer read %q, %v; want %q", got, err, want)
		}
		peerSends(t, far, plainOK) // this fails if the client is still writing
		if o := await(t, done); o.err != nil || string(o.body) != "{}" {
			t.Fatalf("Do = %+v, %q, %v; want the answer", o.resp, o.body, o.err)
		}
	})

	t.Run("a request that is not valid is the caller's mistake, and nothing is dialled", func(t *testing.T) {
		p, _, c := rig(t)
		if o := await(t, inBackground(t.Context(), c, getOf("/a b"))); !errors.Is(o.err, ErrInvalid) ||
			errors.Is(o.err, ErrMalformed) || o.resp != nil || o.ex.Sent {
			t.Fatalf("Do = %+v, %+v, %v; want ErrInvalid, nothing sent", o.resp, o.ex, o.err)
		}
		p.noMore(t)
	})

	t.Run("trailers come in the Exchange, and the headers that the sink has got stay as they are", func(t *testing.T) {
		for end, c := range map[string]struct {
			trailers []Header
			err      error
		}{
			"X-Sum: 9\r\n\r\n":             {[]Header{{Name: "X-Sum", Value: "9", Raw: "X-Sum: 9"}}, nil},
			"X-Sum: 9\r\nbad line\r\n\r\n": {[]Header{{Name: "X-Sum", Value: "9", Raw: "X-Sum: 9"}}, ErrMalformed},
			"\r\n":                         {nil, nil},
		} {
			p, _, cl := rig(t)
			o, _, _ := answered(t, p, cl, getOf("/things/v1/"),
				"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n"+end)
			if !errors.Is(o.err, c.err) || o.resp == nil || len(o.resp.Headers) != 1 || string(o.body) != "{}" ||
				!reflect.DeepEqual(o.ex.Trailers, c.trailers) {
				t.Errorf("%q: Do = %+v, %q, trailers %+v, %v; want one header, trailers %+v and %v", end, o.resp, o.body,
					o.ex.Trailers, o.err, c.trailers, c.err)
			}
		}
	})

	t.Run("keeps one connection open across exchanges", func(t *testing.T) {
		p, _, c := rig(t)
		o, conn, br := answered(t, p, c, getOf("/things/v1/0"), plainOK)
		if o.err != nil || o.ex.Reused {
			t.Fatalf("exchange 1: Do = %+v, %v; want a new connection", o.ex, o.err)
		}
		for i := 1; i < 3; i++ {
			if o := answeredOn(t, c, conn, br, getOf("/things/v1/"+strconv.Itoa(i)), plainOK); o.err != nil || !o.ex.Reused {
				t.Fatalf("exchange %d: Do = %+v, %v; want the connection reused", i+1, o.ex, o.err)
			}
		}
		p.noMore(t)
	})

	t.Run("opens a new connection when the peer closed the idle one", func(t *testing.T) {
		p, _, c := rig(t)
		o, conn, _ := answered(t, p, c, getOf("/things/v1/"), plainOK)
		if o.err != nil {
			t.Fatal(o.err)
		}
		conn.Close()
		if o, _, _ := answered(t, p, c, getOf("/things/v1/Systems"), plainOK); o.err != nil || o.ex.Reused {
			t.Fatalf("Do = %+v, %v; want the answer over a new connection", o.ex, o.err)
		}
	})

	t.Run("Close closes the open connection", func(t *testing.T) {
		p, _, c := rig(t)
		o, _, br := answered(t, p, c, getOf("/things/v1/"), plainOK)
		if o.err != nil {
			t.Fatal(o.err)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := br.ReadByte(); err != io.EOF {
			t.Fatalf("the peer read %v after Close, want the connection closed", err)
		}
	})

	t.Run("times each step on its clock, and only the exchange on a reused connection", func(t *testing.T) {
		p, clk, c := rig(t)
		s := &stall{clk: clk}
		c.Dial = s.dial(3 * time.Millisecond)
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		conn, br := p.next(t, done)
		receive(t, br)
		s.set(20 * time.Millisecond)
		peerSends(t, conn, plainOK)
		want := Timing{Connect: 3 * time.Millisecond, FirstByte: 20 * time.Millisecond, Total: 23 * time.Millisecond}
		if o := await(t, done); o.err != nil || o.ex.Timing != want {
			t.Fatalf("first exchange: Do = %+v, %v; want timing %+v", o.ex, o.err, want)
		}
		done = inBackground(t.Context(), c, getOf("/things/v1/Systems"))
		receive(t, br)
		s.set(7 * time.Millisecond)
		peerSends(t, conn, plainOK)
		want = Timing{FirstByte: 7 * time.Millisecond, Total: 7 * time.Millisecond}
		if o := await(t, done); o.err != nil || o.ex.Timing != want || !o.ex.Reused {
			t.Fatalf("second exchange: Do = %+v, %v; want timing %+v on the reused connection", o.ex, o.err, want)
		}
	})

	t.Run("times the TLS handshake apart from the connect", func(t *testing.T) {
		clk := clock.NewDriven(epoch)
		cert := selfSigned(t)
		p := newPeer(t, &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			clk.Advance(4 * time.Millisecond)
			return &cert, nil
		}})
		c := newClient(p, clk)
		s := &stall{clk: clk}
		c.Dial = s.dial(3 * time.Millisecond)
		c.TLS = &tls.Config{InsecureSkipVerify: true} // the peer's certificate is made for this test
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		conn, br := p.next(t, done)
		receive(t, br)
		s.set(20 * time.Millisecond)
		peerSends(t, conn, plainOK)
		want := Timing{Connect: 3 * time.Millisecond, TLS: 4 * time.Millisecond, FirstByte: 20 * time.Millisecond,
			Total: 27 * time.Millisecond}
		if o := await(t, done); o.err != nil || o.ex.Timing != want {
			t.Fatalf("Do = %+v, %v; want timing %+v", o.ex, o.err, want)
		}
	})

	t.Run("the timeout runs on the clock and closes the connection", func(t *testing.T) {
		p, clk, c := rig(t)
		c.Timeout = 30 * time.Second
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		conn, br := p.next(t, done)
		receive(t, br)
		armed(t, clk)
		clk.Advance(30 * time.Second)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) || o.resp != nil {
			t.Fatalf("Do = %+v, %v; want ErrTimeout and no response", o.resp, o.err)
		}
		if _, err := br.ReadByte(); err != io.EOF {
			t.Fatalf("the peer read %v after the timeout, want the connection closed", err)
		}
		conn.Close()
	})

	t.Run("an answer read once the timeout has passed is not taken, nor its connection kept", func(t *testing.T) {
		p, clk, c := rig(t)
		c.Timeout = 30 * time.Second
		dial := c.Dial
		// A TLS connection tells the peer of its close before it closes, and the peer may answer in between.
		c.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			return &closeAfterRead{Conn: conn, read: make(chan struct{})}, err
		}
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		conn, br := p.next(t, done)
		receive(t, br)
		armed(t, clk)
		clk.Advance(30 * time.Second)
		peerSends(t, conn, plainOK)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) {
			t.Fatalf("Do = %+v, %v; want ErrTimeout", o.resp, o.err)
		}
		if o, _, _ := answered(t, p, c, getOf("/things/v1/Systems"), plainOK); o.err != nil || o.ex.Reused || o.ex.Resent {
			t.Fatalf("Do = %+v, %v; want the next request sent once, over a new connection", o.ex, o.err)
		}
	})

	t.Run("the timeout covers writing the request", func(t *testing.T) {
		clk := clock.NewDriven(epoch)
		near, far := net.Pipe() // far is never read, so the write blocks
		t.Cleanup(func() { far.Close() })
		writing := make(chan struct{})
		c := &Client{Addr: "peer:443", Clock: clk, Timeout: 30 * time.Second,
			Dial: func(context.Context, string, string) (net.Conn, error) { return writeSignal{near, writing}, nil }}
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		select {
		case <-writing:
		case o := <-done:
			t.Fatalf("Do = %+v, %v before writing the request", o.resp, o.err)
		case <-time.After(failsafe):
			t.Fatal("the client never wrote the request")
		}
		if err := clk.BlockUntil(1, failsafe); err != nil {
			t.Fatalf("no timer armed for the timeout while the request is written: %v", err)
		}
		clk.Advance(30 * time.Second)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) || o.resp != nil {
			t.Fatalf("Do = %+v, %v; want ErrTimeout and no response", o.resp, o.err)
		}
	})

	t.Run("a context already done sends nothing, on a new connection or a kept one", func(t *testing.T) {
		p, _, c := rig(t)
		done, cancel := context.WithCancel(t.Context())
		cancel()
		if o := await(t, inBackground(done, c, getOf("/things/v1/"))); !errors.Is(o.err, context.Canceled) || o.ex.Sent {
			t.Fatalf("Do = %+v, %v; want context.Canceled, nothing sent", o.ex, o.err)
		}
		if o, _, _ := answered(t, p, c, getOf("/things/v1/"), plainOK); o.err != nil {
			t.Fatal(o.err)
		}
		if o := await(t, inBackground(done, c, getOf("/things/v1/Systems"))); !errors.Is(o.err, context.Canceled) ||
			o.ex.Sent {
			t.Fatalf("Do on the kept connection = %+v, %v; want context.Canceled, nothing sent", o.ex, o.err)
		}
		p.noMore(t)
	})

	t.Run("a request's own timeout counts from its write; the dial and handshake keep the client's", func(t *testing.T) {
		clk := clock.NewDriven(epoch)
		near, far := net.Pipe() // far is never read, so the handshake stalls
		t.Cleanup(func() { far.Close() })
		c := &Client{Addr: "peer:443", Clock: clk, Timeout: 30 * time.Second, TLS: &tls.Config{InsecureSkipVerify: true},
			Dial: func(context.Context, string, string) (net.Conn, error) { return near, nil }}
		long := getOf("/things/v1/")
		long.Timeout = 90 * time.Second
		done := inBackground(t.Context(), c, long)
		if err := clk.BlockUntil(1, failsafe); err != nil {
			t.Fatalf("no timer armed for the handshake: %v", err)
		}
		clk.Advance(30 * time.Second)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) || o.ex.Sent {
			t.Fatalf("Do = %+v, %v; want ErrTimeout at the client's timeout, nothing written", o.ex, o.err)
		}
	})

	t.Run("a request's own timeout shorter than the client's ends its exchange", func(t *testing.T) {
		p, clk, c := rig(t)
		c.Timeout = 30 * time.Second
		short := getOf("/things/v1/")
		short.Timeout = 10 * time.Second
		done := inBackground(t.Context(), c, short)
		_, br := p.next(t, done)
		receive(t, br)
		armed(t, clk)
		clk.Advance(10 * time.Second)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) {
			t.Fatalf("Do = %+v, %v; want ErrTimeout at the request's own 10 s", o.resp, o.err)
		}
	})

	t.Run("a request's own timeout holds for its exchange alone", func(t *testing.T) {
		p, clk, c := rig(t)
		c.Timeout = 30 * time.Second
		long := getOf("/things/v1/")
		long.Timeout = 90 * time.Second
		done := inBackground(t.Context(), c, long)
		conn, br := p.next(t, done)
		receive(t, br)
		armed(t, clk)
		clk.Advance(90*time.Second - time.Nanosecond)
		peerSends(t, conn, plainOK)
		if o := await(t, done); o.err != nil || o.resp == nil || o.resp.Status != 200 {
			t.Fatalf("Do = %+v, %v; want the 200 inside the request's own timeout", o.resp, o.err)
		}
		done = inBackground(t.Context(), c, getOf("/things/v1/"))
		receive(t, br)
		armed(t, clk)
		clk.Advance(30 * time.Second)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) {
			t.Fatalf("Do = %+v, %v; want ErrTimeout at the client's timeout for the next request", o.resp, o.err)
		}
	})

	t.Run("cancelling the context ends the exchange", func(t *testing.T) {
		p, _, c := rig(t)
		ctx, cancel := context.WithCancel(t.Context())
		done := inBackground(ctx, c, getOf("/things/v1/"))
		_, br := p.next(t, done)
		receive(t, br)
		cancel()
		if o := await(t, done); !errors.Is(o.err, context.Canceled) {
			t.Fatalf("Do error %v, want context.Canceled", o.err)
		}
		if _, err := br.ReadByte(); err != io.EOF {
			t.Fatalf("the peer read %v after the cancel, want the connection closed", err)
		}
	})

	t.Run("a refused connection is an error with no response", func(t *testing.T) {
		clk := clock.NewDriven(epoch)
		c := &Client{Addr: "127.0.0.1:1", Clock: clk, Timeout: time.Hour,
			Dial: func(context.Context, string, string) (net.Conn, error) { return nil, syscall.ECONNREFUSED }}
		o := await(t, inBackground(t.Context(), c, getOf("/things/v1/")))
		if !errors.Is(o.err, syscall.ECONNREFUSED) || o.resp != nil || o.ex.Sent {
			t.Fatalf("Do = %+v, %+v, %v; want ECONNREFUSED, no response, nothing sent", o.resp, o.ex, o.err)
		}
	})

	t.Run("a malformed response is an error wrapping ErrMalformed", func(t *testing.T) {
		p, _, c := rig(t)
		if o, _, _ := answered(t, p, c, getOf("/things/v1/"), "HTTP/1.1 2000 OK\r\nContent-Length: 0\r\n\r\n"); !errors.Is(o.err,
			ErrMalformed) {
			t.Fatalf("Do error %v, want ErrMalformed", o.err)
		}
	})

	t.Run("an answer that breaks in its head returns no response, and the head as far as it came", func(t *testing.T) {
		const cut = "HTTP/1.1 201 Created\r\nX-Auth-Token: t\r\nLocation: /s/1\r\n"
		want := &Response{Status: 201, Reason: "Created", Headers: []Header{{Name: "X-Auth-Token", Value: "t",
			Raw: "X-Auth-Token: t"}, {Name: "Location", Value: "/s/1", Raw: "Location: /s/1"}}}
		for name, c := range map[string]struct {
			end  func(conn net.Conn, clk *clock.Driven, cancel func())
			want error
		}{
			"by the end of the stream": {func(conn net.Conn, _ *clock.Driven, _ func()) { conn.Close() }, io.ErrUnexpectedEOF},
			"by the timeout": {func(_ net.Conn, clk *clock.Driven, _ func()) {
				armed(t, clk)
				clk.Advance(time.Hour)
			}, ErrTimeout},
			"by a cancel": {func(_ net.Conn, _ *clock.Driven, cancel func()) { cancel() }, context.Canceled},
		} {
			t.Run(name, func(t *testing.T) {
				p, clk := newPeer(t, nil), clock.NewDriven(epoch)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				cl := newClient(p, clk)
				got := &readSignal{want: len(cut), read: make(chan struct{})}
				cl.Dial = got.dial
				done := inBackground(ctx, cl, getOf("/things/v1/"))
				conn, br := p.next(t, done)
				receive(t, br)
				peerSends(t, conn, cut)
				select {
				case <-got.read:
				case <-time.After(failsafe):
					t.Fatal("the client did not read the head")
				}
				c.end(conn, clk, cancel)
				o := await(t, done)
				if !errors.Is(o.err, c.want) || o.resp != nil || !reflect.DeepEqual(o.ex.Head, want) {
					t.Fatalf("Do = %+v, head %+v, %v; want no response, the head %+v and %v", o.resp, o.ex.Head, o.err, want,
						c.want)
				}
			})
		}
		t.Run("a whole answer leaves no partial head", func(t *testing.T) {
			p, _, c := rig(t)
			if o, _, _ := answered(t, p, c, getOf("/things/v1/"), plainOK); o.err != nil || o.resp == nil || o.ex.Head != nil ||
				!o.ex.Sent || o.ex.Resent {
				t.Fatalf("Do = %+v, %+v, %v; want the answer, sent once, no partial head", o.resp, o.ex, o.err)
			}
		})
	})

	t.Run("a failed handshake is ErrHandshake and closes the socket", func(t *testing.T) {
		p, _, c := rig(t)
		c.TLS = &tls.Config{InsecureSkipVerify: true} // the peer speaks no TLS at all
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		conn, br := p.next(t, done)
		if _, err := br.Peek(1); err != nil {
			t.Fatalf("no client hello: %v", err)
		}
		peerSends(t, conn, plainOK)
		if o := await(t, done); !errors.Is(o.err, ErrHandshake) || o.resp != nil || o.ex.Sent {
			t.Fatalf("Do = %+v, %+v, %v; want ErrHandshake, nothing sent", o.resp, o.ex, o.err)
		}
		if _, err := io.Copy(io.Discard, br); err != nil {
			t.Fatalf("the peer read %v after the failed handshake, want the socket closed", err)
		}
	})
}

// closedByClient fails the test unless the client has closed the connection. The peer has not.
func closedByClient(t *testing.T, br *bufio.Reader) {
	t.Helper()
	if b, err := br.ReadByte(); err != io.EOF {
		t.Fatalf("the peer read %q, %v on the old connection, want the client to have closed it", b, err)
	}
}

func TestClientConnection(t *testing.T) {
	// The peers below do not close the connection, so if it is closed, the client did it because of the answer.
	for name, c := range map[string]struct {
		answer string
		ends   bool // the end of the stream is the end of the body, so the peer has to end its side
	}{
		"an HTTP/1.0 answer":          {"HTTP/1.0 200 OK\r\nContent-Length: 2\r\n\r\n{}", false},
		"a body that runs to the end": {"HTTP/1.1 200 OK\r\n\r\n{}", true},
	} {
		t.Run(name+" closes the connection, and the next request opens another", func(t *testing.T) {
			p, _, cl := rig(t)
			done := inBackground(t.Context(), cl, getOf("/things/v1/"))
			conn, br := p.next(t, done)
			receive(t, br)
			peerSends(t, conn, c.answer)
			if c.ends {
				if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
					t.Fatal(err)
				}
			}
			if o := await(t, done); o.err != nil || string(o.body) != "{}" {
				t.Fatalf("Do = %+v, %q, %v; want the answer", o.resp, o.body, o.err)
			}
			closedByClient(t, br)
			if o, _, _ := answered(t, p, cl, getOf("/things/v1/Systems"), plainOK); o.err != nil || o.ex.Reused {
				t.Fatalf("Do = %+v, %v; want the answer over a new connection", o.ex, o.err)
			}
		})
	}

	t.Run("bytes buffered after an answer: the connection closed, the next request on a new one", func(t *testing.T) {
		p, _, c := rig(t)
		stale := plainOK + "HTTP/1.1 201 Created\r\nX-Auth-Token: stale\r\nContent-Length: 0\r\n\r\n"
		o, _, br := answered(t, p, c, getOf("/things/v1/"), stale)
		if o.err != nil || string(o.body) != "{}" {
			t.Fatalf("Do = %+v, %q, %v; want the first answer", o.resp, o.body, o.err)
		}
		closedByClient(t, br)
		o, _, _ = answered(t, p, c, getOf("/things/v1/Systems"), "HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\nmine")
		if o.err != nil || o.ex.Reused || o.resp.Status != 200 || string(o.body) != "mine" {
			t.Fatalf("Do = %+v, %+v, %q, %v; want its own answer over a new connection", o.resp, o.ex, o.body, o.err)
		}
	})

	past := "HTTP/1.1 200 OK\r\nContent-Length: 1\r\n\r\n{" // the answer has one byte more than its length says
	t.Run("bytes that arrive past an answer's end: the next request on a new connection alone", func(t *testing.T) {
		for name, answer := range map[string]string{"a short Content-Length": past,
			"a 204 with a body": "HTTP/1.1 204 No Content\r\n\r\n"} {
			for _, method := range []string{"GET", "POST"} {
				t.Run(name+", "+method, func(t *testing.T) {
					p, _, c := rig(t)
					var raw net.Conn
					dial := c.Dial
					c.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
						conn, err := dial(ctx, network, addr)
						raw = conn
						return conn, err
					}
					o, conn, _ := answered(t, p, c, getOf("/things/v1/"), answer)
					if o.err != nil {
						t.Fatal(o.err)
					}
					peerSends(t, conn, "}")
					untilReadable(t, raw)
					next := getOf("/things/v1/Systems")
					next.Method = method
					o, _, _ = answered(t, p, c, next, plainOK)
					if o.err != nil || string(o.body) != "{}" || o.ex.Reused || o.ex.Resent {
						t.Fatalf("Do = %+v, %q, %v; want its own answer over a new connection, sent there alone",
							o.ex, o.body, o.err)
					}
					p.noMore(t)
				})
			}
		}
	})

	t.Run("bytes past an answer's end read off the socket with it, in a TLS record of their own", func(t *testing.T) {
		p, _, c := rig(t)
		c.TLS = &tls.Config{InsecureSkipVerify: true} // the peer's certificate is made for this test
		conf := &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}}
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		socket, _ := p.next(t, done)
		gathered := &gather{Conn: socket}
		conn := tls.Server(gathered, conf)
		receive(t, bufio.NewReader(conn))
		gathered.on = true
		peerSends(t, conn, past)
		peerSends(t, conn, "}")
		if _, err := socket.Write(gathered.held); err != nil {
			t.Fatal(err)
		}
		if o := await(t, done); o.err != nil {
			t.Fatal(o.err)
		}
		done = inBackground(t.Context(), c, getOf("/things/v1/Systems"))
		socket, _ = p.next(t, done)
		conn = tls.Server(socket, conf)
		receive(t, bufio.NewReader(conn))
		peerSends(t, conn, plainOK)
		if o := await(t, done); o.err != nil || string(o.body) != "{}" || o.ex.Reused || o.ex.Resent {
			t.Fatalf("Do = %+v, %q, %v; want its own answer over a new connection", o.ex, o.body, o.err)
		}
	})

	t.Run("a TLS connection that is quiet is kept", func(t *testing.T) {
		p := newPeer(t, &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}})
		c := newClient(p, clock.NewDriven(epoch))
		c.TLS = &tls.Config{InsecureSkipVerify: true} // the peer's certificate is made for this test
		o, conn, br := answered(t, p, c, getOf("/things/v1/"), plainOK)
		if o.err != nil {
			t.Fatal(o.err)
		}
		for range 3 {
			if o := answeredOn(t, c, conn, br, getOf("/things/v1/Systems"), plainOK); o.err != nil || !o.ex.Reused {
				t.Fatalf("Do = %+v, %v; want the answer over the kept connection", o.ex, o.err)
			}
		}
		p.noMore(t)
	})

	// strayed sends a second request on a kept connection. The peer sends the late rest of its first answer, then the second.
	strayed := func(t *testing.T, method string) (*peer, <-chan outcome) {
		t.Helper()
		p, _, c := rig(t)
		o, conn, br := answered(t, p, c, getOf("/things/v1/"), past)
		if o.err != nil {
			t.Fatal(o.err)
		}
		r := getOf("/things/v1/Systems")
		r.Method = method
		done := inBackground(t.Context(), c, r)
		receive(t, br)
		peerSends(t, conn, "}\r\n"+plainOK)
		return p, done
	}
	t.Run("a reused connection whose first line is no status line is replaced once", func(t *testing.T) {
		p, done := strayed(t, "GET")
		conn, br := p.next(t, done)
		if got := receive(t, br); got.Target != "/things/v1/Systems" {
			t.Fatalf("the replacement carried %s, want the request again", got.Target)
		}
		peerSends(t, conn, plainOK)
		if o := await(t, done); o.err != nil || string(o.body) != "{}" || o.ex.Reused || !o.ex.Resent || !o.ex.Answered {
			t.Fatalf("Do = %+v, %q, %v; want the answer over the new connection, the request resent", o.ex, o.body, o.err)
		}
		p.noMore(t)
	})
	t.Run("a replacement whose first line is no status line is the error, with no third connection", func(t *testing.T) {
		p, done := strayed(t, "GET")
		conn, br := p.next(t, done)
		receive(t, br)
		peerSends(t, conn, "}\r\n")
		if o := await(t, done); !errors.Is(o.err, ErrMalformed) || o.resp != nil || !o.ex.Resent {
			t.Fatalf("Do = %+v, %v; want ErrMalformed, the request resent", o.ex, o.err)
		}
		p.noMore(t)
	})
	t.Run("a replacement that is not answered says so, although the first connection had sent something", func(t *testing.T) {
		p, done := strayed(t, "GET")
		conn, br := p.next(t, done)
		receive(t, br)
		conn.Close()
		if o := await(t, done); !errors.Is(o.err, io.ErrUnexpectedEOF) || o.ex.Answered || !o.ex.Resent {
			t.Fatalf("Do = %+v, %v; want io.ErrUnexpectedEOF, the request resent, no answer", o.ex, o.err)
		}
		p.noMore(t)
	})
	t.Run("a POST is not sent again after a first line that is no status line", func(t *testing.T) {
		p, done := strayed(t, "POST")
		if o := await(t, done); !errors.Is(o.err, ErrMalformed) || o.resp != nil || !o.ex.Answered || o.ex.Resent {
			t.Fatalf("Do = %+v, %v; want ErrMalformed, the request sent once", o.ex, o.err)
		}
		p.noMore(t)
	})

	// failing sends r as the second request on a kept connection. The peer reads it, and closes or resets the connection without
	// an answer.
	failing := func(t *testing.T, c *Client, p *peer, r *Request, reset bool) (<-chan outcome, *IncomingRequest) {
		t.Helper()
		o, conn, br := answered(t, p, c, getOf("/things/v1/"), plainOK)
		if o.err != nil {
			t.Fatal(o.err)
		}
		done := inBackground(t.Context(), c, r)
		first := receive(t, br)
		if reset {
			conn.(*net.TCPConn).SetLinger(0)
		}
		conn.Close()
		return done, first
	}
	post := func() *Request {
		return &Request{Method: "POST", Target: "/things/v1/SessionService/Sessions", Proto: "HTTP/1.1",
			Headers: []Header{{Name: "Host", Value: "peer"}, {Name: "Content-Length", Value: "4"}},
			Body:    []byte("{\"\"}"), Resend: true}
	}
	for _, reset := range []bool{false, true} {
		t.Run(fmt.Sprintf("a reused connection that fails before any answer byte is replaced once (reset %v)", reset),
			func(t *testing.T) {
				p, _, c := rig(t)
				done, first := failing(t, c, p, post(), reset)
				conn, br := p.next(t, done)
				again, err := ReadRequest(br)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(again.Body)
				if err != nil || again.Method != first.Method || again.Target != first.Target || string(body) != "{\"\"}" {
					t.Fatalf("the replacement carried %s %s with body %q (%v); want the request again, body and all",
						again.Method, again.Target, body, err)
				}
				peerSends(t, conn, plainOK)
				if o := await(t, done); o.err != nil || o.ex.Reused || !o.ex.Answered || !o.ex.Sent || !o.ex.Resent {
					t.Fatalf("Do = %+v, %v; want the answer over the new connection, the request resent", o.ex, o.err)
				}
				p.noMore(t)
			})
	}

	for method, repeated := range map[string]bool{"GET": true, "HEAD": true, "OPTIONS": true, "PUT": true, "DELETE": true,
		"POST": false, "PATCH": false, "CONNECT": false, "SUBSCRIBE": false, "get": false} {
		for _, reset := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s on a reused connection that fails is sent again: %v (reset %v)", method, repeated, reset),
				func(t *testing.T) {
					p, _, c := rig(t)
					r := getOf("/things/v1/Systems")
					r.Method = method
					done, _ := failing(t, c, p, r, reset)
					if repeated {
						conn, br := p.next(t, done)
						receive(t, br)
						peerSends(t, conn, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
						if o := await(t, done); o.err != nil || !o.ex.Resent {
							t.Fatalf("Do = %+v, %v; want the answer to the second", o.ex, o.err)
						}
					} else if o := await(t, done); o.err == nil || o.resp != nil || o.ex.Answered || !o.ex.Sent || o.ex.Resent {
						t.Fatalf("Do = %+v, %+v, %v; want the failure, no answer, the request sent once", o.resp, o.ex, o.err)
					}
					p.noMore(t)
				})
		}
	}

	t.Run("a request that is sent only once goes on a new connection when the peer closed the kept one while it sat idle",
		func(t *testing.T) {
			p, _, c := rig(t)
			var raw net.Conn
			dial := c.Dial
			c.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := dial(ctx, network, addr)
				if raw == nil {
					raw = conn
				}
				return conn, err
			}
			o, conn, _ := answered(t, p, c, getOf("/things/v1/"), plainOK)
			if o.err != nil {
				t.Fatal(o.err)
			}
			conn.Close()
			untilReadable(t, raw)
			once := getOf("/things/v1/Systems")
			once.Method = "POST"
			done := inBackground(t.Context(), c, once)
			fresh, br := p.next(t, done)
			receive(t, br)
			peerSends(t, fresh, plainOK)
			if o := await(t, done); o.err != nil || o.ex.Reused || o.ex.Resent || !o.ex.Answered {
				t.Fatalf("Do = %+v, %v; want the answer over a new connection, the request sent there alone", o.ex, o.err)
			}
			p.noMore(t)
		})

	t.Run("a request that is sent only once goes on the kept connection while the peer keeps it open", func(t *testing.T) {
		p, _, c := rig(t)
		o, conn, br := answered(t, p, c, getOf("/things/v1/"), plainOK)
		if o.err != nil {
			t.Fatal(o.err)
		}
		once := getOf("/things/v1/Systems")
		once.Method = "POST"
		if o := answeredOn(t, c, conn, br, once, plainOK); o.err != nil || !o.ex.Reused {
			t.Fatalf("Do = %+v, %v; want the answer over the kept connection", o.ex, o.err)
		}
		p.noMore(t)
	})

	t.Run("a replacement that fails as well is the error, with no third connection", func(t *testing.T) {
		p, _, c := rig(t)
		done, _ := failing(t, c, p, getOf("/things/v1/Systems"), false)
		conn, br := p.next(t, done)
		receive(t, br)
		conn.Close()
		if o := await(t, done); o.err == nil || o.resp != nil || o.ex.Answered || !o.ex.Resent {
			t.Fatalf("Do = %+v, %+v, %v; want the failure, no answer, the request resent", o.resp, o.ex, o.err)
		}
		p.noMore(t)
	})

	t.Run("a replacement's dial is held to the client's timeout, not what is left of the request's own", func(t *testing.T) {
		p, clk, c := rig(t)
		c.Timeout = 30 * time.Second
		dialled, redialling := 0, make(chan struct{})
		c.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if dialled++; dialled > 1 {
				close(redialling)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
		long := getOf("/things/v1/Systems")
		long.Timeout = 90 * time.Second
		done, _ := failing(t, c, p, long, false)
		select {
		case <-redialling:
		case o := <-done:
			t.Fatalf("Do = %+v, %v before a replacement was dialled", o.ex, o.err)
		case <-time.After(failsafe):
			t.Fatal("no replacement was dialled")
		}
		clk.Advance(30 * time.Second)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) || !o.ex.Sent || o.ex.Written {
			t.Fatalf("Do = %+v, %v; want ErrTimeout at the client's 30 s for the replacement's dial, the request sent but"+
				" not written there", o.ex, o.err)
		}
	})

	t.Run("a replacement that cannot connect is the error, the request sent once", func(t *testing.T) {
		p, _, c := rig(t)
		dialled := 0
		c.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if dialled++; dialled > 1 {
				return nil, syscall.ECONNREFUSED
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
		done, _ := failing(t, c, p, getOf("/things/v1/Systems"), false)
		if o := await(t, done); !errors.Is(o.err, syscall.ECONNREFUSED) || !o.ex.Sent || o.ex.Resent {
			t.Fatalf("Do = %+v, %v; want the refusal, the request sent once and not resent", o.ex, o.err)
		}
	})

	t.Run("a new connection that fails before any answer byte is not replaced", func(t *testing.T) {
		p, _, c := rig(t)
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		conn, br := p.next(t, done)
		receive(t, br)
		conn.Close()
		if o := await(t, done); !errors.Is(o.err, io.ErrUnexpectedEOF) || o.resp != nil || !o.ex.Sent || o.ex.Resent {
			t.Fatalf("Do = %+v, %+v, %v; want io.ErrUnexpectedEOF, no response, the request sent once", o.resp, o.ex, o.err)
		}
		p.noMore(t)
	})

	t.Run("a reused connection that fails after an answer byte is not replaced", func(t *testing.T) {
		for name, partial := range map[string]string{
			"cut in its first line":                   "HTTP/1.1 200",
			"malformed past its first line":           "HTTP/1.1 200 OK\r\nno colon\r\n\r\n",
			"malformed after an interim response":     "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 2000 OK\r\n\r\n",
			"malformed in too many interim responses": strings.Repeat("HTTP/1.1 100 Continue\r\n\r\n", maxInterim+1),
		} {
			t.Run(name, func(t *testing.T) {
				p, _, c := rig(t)
				o, conn, br := answered(t, p, c, getOf("/things/v1/"), plainOK)
				if o.err != nil {
					t.Fatal(o.err)
				}
				done := inBackground(t.Context(), c, getOf("/things/v1/Systems"))
				receive(t, br)
				peerSends(t, conn, partial)
				conn.Close()
				if o := await(t, done); o.err == nil || o.resp != nil || !o.ex.Answered {
					t.Fatalf("Do = %+v, %+v, %v; want the failure, answered", o.resp, o.ex, o.err)
				}
				p.noMore(t)
			})
		}
	})

	t.Run("a reused connection that times out is not replaced", func(t *testing.T) {
		p, clk, c := rig(t)
		c.Timeout = 30 * time.Second
		o, _, br := answered(t, p, c, getOf("/things/v1/"), plainOK)
		if o.err != nil || !o.ex.Written {
			t.Fatalf("Do = %+v, %v; want the answer, the request written", o.ex, o.err)
		}
		done := inBackground(t.Context(), c, getOf("/things/v1/Systems"))
		receive(t, br)
		armed(t, clk)
		clk.Advance(30 * time.Second)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) || !o.ex.Reused || !o.ex.Sent || !o.ex.Written {
			t.Fatalf("Do = %+v, %v; want ErrTimeout on the reused connection, the request written", o.ex, o.err)
		}
		closedByClient(t, br)
		p.noMore(t)
	})
}

func TestClientBody(t *testing.T) {
	const max = 1024
	for name, body := range map[string]func(net.Conn) error{
		"a Content-Length body": func(c net.Conn) error {
			return endless(c, "HTTP/1.1 200 OK\r\nContent-Length: "+strconv.Itoa(1<<40)+"\r\n\r\n", strings.Repeat("a", 4096))
		},
		"a chunked body": func(c net.Conn) error {
			return endless(c, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n",
				"1000\r\n"+strings.Repeat("a", 0x1000)+"\r\n")
		},
		"a body to the end of the stream": func(c net.Conn) error {
			return endless(c, "HTTP/1.1 200 OK\r\n\r\n", strings.Repeat("a", 4096))
		},
	} {
		t.Run(name+" that never ends: the first MaxBody bytes, the error, the connection closed", func(t *testing.T) {
			p, _, c := rig(t)
			c.MaxBody = max
			var before runtime.MemStats
			runtime.ReadMemStats(&before)
			done := inBackground(t.Context(), c, getOf("/things/v1/"))
			conn, br := p.next(t, done)
			receive(t, br)
			wrote := make(chan error, 1)
			go func() { wrote <- body(conn) }()
			o := await(t, done)
			var after runtime.MemStats
			runtime.ReadMemStats(&after)
			if o.resp == nil || o.resp.Status != 200 || len(o.body) != max || !errors.Is(o.err, bounded.ErrTooLong) {
				t.Fatalf("Do = %+v with %d bytes, %v; want the head, %d bytes and the error", o.resp, len(o.body), o.err, max)
			}
			// The writing ends when the client closes, or else at the deadline of the peer. The error tells which.
			if err := <-wrote; errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("the peer could still write: the client did not close the connection")
			}
			if grew := after.TotalAlloc - before.TotalAlloc; grew > 16<<20 {
				t.Fatalf("the exchange allocated %d bytes for a %d-byte cap", grew, max)
			}
			if o, _, _ := answered(t, p, c, getOf("/things/v1/Systems"), plainOK); o.err != nil || o.ex.Reused {
				t.Fatalf("Do = %+v, %v; want the next answer over a new connection", o.ex, o.err)
			}
		})
	}

	for name, answer := range map[string]string{
		"Content-Length": "HTTP/1.1 200 OK\r\nContent-Length: 1024\r\n\r\n" + strings.Repeat("a", max),
		"chunked": "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n200\r\n" + strings.Repeat("a", 512) +
			"\r\n200\r\n" + strings.Repeat("a", 512) + "\r\n0\r\n\r\n",
	} {
		t.Run("a "+name+" body of exactly MaxBody is kept whole and the connection with it", func(t *testing.T) {
			p, _, c := rig(t)
			c.MaxBody = max
			o, conn, br := answered(t, p, c, getOf("/things/v1/"), answer)
			if o.err != nil || len(o.body) != max {
				t.Fatalf("Do kept %d bytes, %v; want %d and no error", len(o.body), o.err, max)
			}
			if o := answeredOn(t, c, conn, br, getOf("/things/v1/Systems"), plainOK); o.err != nil || !o.ex.Reused {
				t.Fatalf("Do = %+v, %v; want the connection reused", o.ex, o.err)
			}
		})
	}

	t.Run("a sink that stops early leaves the connection closed", func(t *testing.T) {
		p, _, c := rig(t)
		done := withSink(t.Context(), c, getOf("/things/v1/"), func(_ *Response, body io.Reader, kept *bytes.Buffer) error {
			_, err := io.CopyN(kept, body, 1)
			return err
		})
		conn, br := p.next(t, done)
		receive(t, br)
		peerSends(t, conn, plainOK)
		if o := await(t, done); o.err != nil || string(o.body) != "{" {
			t.Fatalf("Do = %q, %v; want the byte the sink took and no error", o.body, o.err)
		}
		closedByClient(t, br)
	})

	for name, answer := range map[string]struct {
		text string
		err  error
	}{
		"a body over the cap": {"HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nabcde", bounded.ErrTooLong},
		"a broken body":       {"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabcXX", ErrMalformed},
	} {
		t.Run(name+" is an error of Do though the sink keeps it to itself", func(t *testing.T) {
			p, _, c := rig(t)
			c.MaxBody = 4
			done := withSink(t.Context(), c, getOf("/things/v1/"), func(_ *Response, body io.Reader, _ *bytes.Buffer) error {
				_, _ = io.Copy(io.Discard, body)
				return nil
			})
			conn, br := p.next(t, done)
			receive(t, br)
			peerSends(t, conn, answer.text)
			if o := await(t, done); !errors.Is(o.err, answer.err) || o.resp == nil {
				t.Fatalf("Do = %+v, %v; want the head and %v", o.resp, o.err, answer.err)
			}
			closedByClient(t, br)
		})
	}

	t.Run("a sink that stops before the rest has come leaves the connection closed", func(t *testing.T) {
		p, _, c := rig(t)
		done := withSink(t.Context(), c, getOf("/things/v1/"), func(_ *Response, body io.Reader, kept *bytes.Buffer) error {
			_, err := io.CopyN(kept, body, 1)
			return err
		})
		conn, br := p.next(t, done)
		receive(t, br)
		peerSends(t, conn, "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\na")
		if o := await(t, done); o.err != nil || string(o.body) != "a" {
			t.Fatalf("Do = %q, %v; want the byte the sink took and no error", o.body, o.err)
		}
		closedByClient(t, br)
	})

	t.Run("a sink's error ends the exchange with it, the head returned", func(t *testing.T) {
		p, _, c := rig(t)
		boom := errors.New("disk full")
		done := withSink(t.Context(), c, getOf("/things/v1/"), func(*Response, io.Reader, *bytes.Buffer) error { return boom })
		conn, br := p.next(t, done)
		receive(t, br)
		peerSends(t, conn, plainOK)
		if o := await(t, done); !errors.Is(o.err, boom) || o.resp == nil || o.resp.Status != 200 {
			t.Fatalf("Do = %+v, %v; want the head and the sink's error", o.resp, o.err)
		}
		closedByClient(t, br)
	})

	t.Run("the timeout covers the body: one that stalls ends the exchange, the head and the bytes kept", func(t *testing.T) {
		p, clk, c := rig(t)
		c.Timeout = 30 * time.Second
		came := make(chan struct{})
		done := withSink(t.Context(), c, getOf("/things/v1/"), func(_ *Response, body io.Reader, kept *bytes.Buffer) error {
			b := make([]byte, 1)
			for {
				n, err := body.Read(b)
				kept.Write(b[:n])
				if kept.Len() == 3 && n > 0 {
					close(came)
				}
				if err != nil {
					return err
				}
			}
		})
		conn, br := p.next(t, done)
		receive(t, br)
		peerSends(t, conn, "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nabc")
		armed(t, clk)
		select { // the timeout has to pass during the body, not before the head was read
		case <-came:
		case <-time.After(failsafe):
			t.Fatal("the body's first bytes never reached the sink")
		}
		clk.Advance(30 * time.Second)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) || o.resp == nil || string(o.body) != "abc" {
			t.Fatalf("Do = %+v, %q, %v; want the head, abc and ErrTimeout", o.resp, o.body, o.err)
		}
		closedByClient(t, br)
	})

	t.Run("a body cut short returns the head, the bytes that came, and the error", func(t *testing.T) {
		p, _, c := rig(t)
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		conn, br := p.next(t, done)
		receive(t, br)
		peerSends(t, conn, "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nabc")
		conn.Close()
		if o := await(t, done); !errors.Is(o.err, io.ErrUnexpectedEOF) || o.resp == nil || string(o.body) != "abc" {
			t.Fatalf("Do = %+v, %q, %v; want the head, abc and io.ErrUnexpectedEOF", o.resp, o.body, o.err)
		}
	})

	const stating = "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 40\r\n\r\n"
	t.Run("an answer to HEAD states a length and has no body, and the connection goes on", func(t *testing.T) {
		p, _, c := rig(t)
		head := getOf("/things/v1/")
		head.Method = "HEAD"
		o, conn, br := answered(t, p, c, head, stating)
		if o.err != nil || o.resp == nil || o.resp.Status != 503 || len(o.body) != 0 {
			t.Fatalf("Do = %+v, %q, %v; want the head, no body and no error", o.resp, o.body, o.err)
		}
		if o := answeredOn(t, c, conn, br, getOf("/things/v1/Systems"), plainOK); o.err != nil || !o.ex.Reused ||
			string(o.body) != "{}" {
			t.Fatalf("the GET after = %+v, %q, %v; want {} over the same connection", o.ex, o.body, o.err)
		}
	})

	t.Run("the same head to a GET promises a body that never comes", func(t *testing.T) {
		p, _, c := rig(t)
		done := inBackground(t.Context(), c, getOf("/things/v1/"))
		conn, br := p.next(t, done)
		receive(t, br)
		peerSends(t, conn, stating)
		conn.Close()
		if o := await(t, done); !errors.Is(o.err, io.ErrUnexpectedEOF) || o.resp == nil {
			t.Fatalf("Do = %+v, %v; want the head and io.ErrUnexpectedEOF", o.resp, o.err)
		}
	})
}

// endless writes head, and then chunk again and again until a write fails. It returns that error.
func endless(c net.Conn, head, chunk string) error {
	if _, err := io.WriteString(c, head); err != nil {
		return err
	}
	b := []byte(chunk)
	for {
		if _, err := c.Write(b); err != nil {
			return err
		}
	}
}

func selfSigned(t *testing.T) tls.Certificate {
	t.Helper()
	cert, err := tlscert.SelfSigned(x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "peer.example"},
		NotBefore: epoch.Add(-time.Hour), NotAfter: epoch.Add(24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	return cert
}
