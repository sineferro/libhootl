// SPDX-License-Identifier: BSD-3-Clause

package wire

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// watched counts the writes of the client that are running.
type watched struct {
	net.Conn
	writes *atomic.Int32
}

func (w watched) Write(b []byte) (int, error) {
	w.writes.Add(1)
	defer w.writes.Add(-1)
	return w.Conn.Write(b)
}

// uploading returns a client whose requests go through a pipe. The pipe holds no bytes, so a write lasts until the server has
// read all of it. For each connection of the client, serve plays the server.
func uploading(t *testing.T, serve func(net.Conn, *bufio.Reader)) (*Client, *clock.Driven, *atomic.Int32) {
	t.Helper()
	clk, writes, dials := clock.NewDriven(epoch), new(atomic.Int32), new(atomic.Int32)
	return &Client{Addr: "peer:80", Clock: clk, Timeout: 30 * time.Second,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			near, far := net.Pipe()
			t.Cleanup(func() { far.Close() })
			dials.Add(1)
			go serve(far, bufio.NewReader(far))
			return watched{near, writes}, nil
		}}, clk, writes
}

func uploadOf(method string, size int) *Request {
	return &Request{Method: method, Target: "/upload", Body: bytes.Repeat([]byte("x"), size),
		Headers: []Header{{Name: "Content-Length", Value: strconv.Itoa(size)}}}
}

const (
	refusal  = "HTTP/1.1 401 Unauthorized\r\nContent-Length: 2\r\n\r\nno"
	accepted = "HTTP/1.1 202 Accepted\r\nContent-Length: 2\r\n\r\nok"
)

// A server may answer before it has read the whole request. The answer must reach the caller, whatever the server does next.
func TestEarlyAnswer(t *testing.T) {
	// afterHead plays a server that answers when it has read the head, and then does what is given.
	afterHead := func(answer string, then func(net.Conn, *IncomingRequest)) func(net.Conn, *bufio.Reader) {
		return func(c net.Conn, br *bufio.Reader) {
			for {
				r, err := ReadRequest(br)
				if err != nil {
					return
				}
				if _, err := io.WriteString(c, answer); err != nil {
					return
				}
				then(c, r)
			}
		}
	}
	stays := func(net.Conn, *IncomingRequest) {}
	closes := func(c net.Conn, _ *IncomingRequest) { c.Close() }
	readsOn := func(_ net.Conn, r *IncomingRequest) { _, _ = io.Copy(io.Discard, r.Body) }
	const size = 1 << 20

	for name, c := range map[string]struct {
		answer  string
		then    func(net.Conn, *IncomingRequest)
		written bool
	}{
		"refused, and the server closes":     {refusal, closes, false},
		"refused, and the server stays open": {refusal, stays, false},
		"accepted, and the server closes":    {accepted, closes, false},
		"accepted, and the server reads on":  {accepted, readsOn, true},
	} {
		t.Run(name, func(t *testing.T) {
			cl, _, writes := uploading(t, afterHead(c.answer, c.then))
			for range 2 {
				r := uploadOf("POST", size)
				r.Resend = true // it must not matter once an answer has come
				o := await(t, inBackground(t.Context(), cl, r))
				if n := writes.Load(); n != 0 {
					t.Errorf("%d writes outlive Do", n)
				}
				if o.err != nil || o.resp == nil || len(o.body) != 2 || !o.ex.Answered || o.ex.Written != c.written ||
					o.ex.Resent {
					t.Fatalf("Do = %+v, %q, %+v, %v; want the answer, Written %v", o.resp, o.body, o.ex, o.err, c.written)
				}
				if kept := cl.conn != nil; kept != c.written {
					t.Fatalf("the connection is kept: %v, want %v", kept, c.written)
				}
			}
		})
	}

	t.Run("accepted, and the server reads no more: the head and the timeout", func(t *testing.T) {
		cl, clk, writes := uploading(t, afterHead(accepted, stays))
		sunk := make(chan struct{})
		done := withSink(t.Context(), cl, uploadOf("POST", size), func(_ *Response, body io.Reader, kept *bytes.Buffer) error {
			defer close(sunk)
			_, err := kept.ReadFrom(body)
			return err
		})
		select {
		case <-sunk:
		case <-time.After(failsafe):
			t.Fatal("the answer never reached the sink")
		}
		clk.Advance(30 * time.Second)
		if o := await(t, done); !errors.Is(o.err, ErrTimeout) || o.resp == nil || string(o.body) != "ok" || o.ex.Written ||
			writes.Load() != 0 {
			t.Fatalf("Do = %+v, %q, %+v, %v; want the answer and ErrTimeout", o.resp, o.body, o.ex, o.err)
		}
	})

	t.Run("a server that sends back what it reads", func(t *testing.T) {
		cl, _, _ := uploading(t, func(c net.Conn, br *bufio.Reader) {
			r, err := ReadRequest(br)
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: "+strconv.FormatInt(r.Length, 10)+"\r\n\r\n")
			_, _ = io.Copy(c, r.Body)
		})
		if o := await(t, inBackground(t.Context(), cl, uploadOf("PUT", size))); o.err != nil || len(o.body) != size ||
			!o.ex.Written {
			t.Fatalf("Do gave %d bytes, %+v, %v; want all of them back", len(o.body), o.ex, o.err)
		}
	})

	t.Run("a sink that stops early, fails or panics leaves no write behind", func(t *testing.T) {
		boom := errors.New("disk full")
		for name, sink := range map[string]func(*Response, io.Reader) error{
			"stops":  func(*Response, io.Reader) error { return nil },
			"fails":  func(*Response, io.Reader) error { return boom },
			"panics": func(*Response, io.Reader) error { panic(boom) },
		} {
			cl, _, writes := uploading(t, afterHead(accepted, stays))
			var err error
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				defer func() {
					if p := recover(); p != nil {
						err = p.(error)
					}
				}()
				_, _, err = cl.Do(t.Context(), uploadOf("POST", size), sink)
			}()
			select {
			case <-ended:
			case <-time.After(failsafe):
				t.Fatalf("%s: Do did not return", name)
			}
			if (err == nil) != (name == "stops") || writes.Load() != 0 || cl.conn != nil {
				t.Errorf("%s: %v, %d writes running, connection %v", name, err, writes.Load(), cl.conn)
			}
		}
	})

	t.Run("an interim answer is no reason to stop", func(t *testing.T) {
		cl, _, _ := uploading(t, func(c net.Conn, br *bufio.Reader) {
			r, err := ReadRequest(br)
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "HTTP/1.1 100 Continue\r\n\r\n")
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(c, refusal)
		})
		if o := await(t, inBackground(t.Context(), cl, uploadOf("POST", size))); o.err != nil || o.resp.Status != 401 ||
			!o.ex.Written || cl.conn == nil {
			t.Fatalf("Do = %+v, %+v, %v; want the 401, the whole request written and the connection kept", o.resp, o.ex, o.err)
		}
	})
}

// Real sockets hold many bytes, and a write into one ends in another way than one into a pipe.
func TestEarlyAnswerOverSockets(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run("TLS "+strconv.FormatBool(secure), func(t *testing.T) {
			var conf *tls.Config
			if secure {
				conf = &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}}
			}
			p := newPeer(t, conf)
			c := newClient(p, clock.NewDriven(epoch))
			if secure {
				c.TLS = &tls.Config{InsecureSkipVerify: true} // the peer's certificate is made for this test
			}
			done := inBackground(t.Context(), c, uploadOf("POST", 32<<20))
			conn, br := p.next(t, done)
			if _, err := ReadRequest(br); err != nil {
				t.Fatal(err)
			}
			peerSends(t, conn, refusal)
			if o := await(t, done); o.err != nil || o.resp.Status != 401 || string(o.body) != "no" || o.ex.Written {
				t.Fatalf("Do = %+v, %q, %+v, %v; want the 401 before the request is written", o.resp, o.body, o.ex, o.err)
			}
			// The server reads all of this one, so the connection is kept, although the answer is a refusal.
			done = inBackground(t.Context(), c, uploadOf("POST", 4<<20))
			conn, br = p.next(t, done)
			for i := range 20 {
				if i > 0 {
					done = inBackground(t.Context(), c, uploadOf("POST", 1<<10))
				}
				receive(t, br)
				peerSends(t, conn, refusal)
				if o := await(t, done); o.err != nil || !o.ex.Written || o.ex.Reused != (i > 0) {
					t.Fatalf("request %d: Do = %+v, %v; want it written, and the connection reused", i, o.ex, o.err)
				}
			}
			p.noMore(t)
		})
	}
}

// lateWrite is a connection whose first Write returns only when the client tries to end it, long after its last byte was taken.
type lateWrite struct {
	net.Conn
	first atomic.Bool
	ended chan struct{}
	end   sync.Once
}

func (c *lateWrite) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if !c.first.Swap(true) {
		<-c.ended
	}
	return n, err
}

func (c *lateWrite) SetWriteDeadline(t time.Time) error {
	defer c.end.Do(func() { close(c.ended) })
	return c.Conn.SetWriteDeadline(t)
}

func (c *lateWrite) Close() error {
	defer c.end.Do(func() { close(c.ended) })
	return c.Conn.Close()
}

// The server has read the whole request, but the client's goroutine has not noticed yet when the answer comes.
func TestWriteThatIsJustOver(t *testing.T) {
	near, far := net.Pipe()
	t.Cleanup(func() { far.Close() })
	conn := &lateWrite{Conn: near, ended: make(chan struct{})}
	c := &Client{Clock: clock.NewDriven(epoch),
		Dial: func(context.Context, string, string) (net.Conn, error) { return conn, nil }}
	br := bufio.NewReader(far)
	if err := far.SetDeadline(time.Now().Add(failsafe)); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		done := inBackground(t.Context(), c, uploadOf("POST", 1<<10))
		receive(t, br)
		peerSends(t, far, refusal)
		if o := await(t, done); o.err != nil || !o.ex.Written || o.ex.Reused != (i > 0) || c.conn == nil {
			t.Fatalf("request %d: Do = %+v, %v; want it written, and the connection kept", i, o.ex, o.err)
		}
	}
}

// failingWrite is a connection whose writes fail, although an answer may be there.
type failingWrite struct{ net.Conn }

func (failingWrite) Write([]byte) (int, error) { return 0, syscall.EPIPE }

func TestWriteFails(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		want   error
	}{
		"with an answer: the answer":                {refusal, nil},
		"without an answer: the error of the write": {"", syscall.EPIPE},
	} {
		t.Run(name, func(t *testing.T) {
			near, far := net.Pipe()
			go func() {
				_, _ = io.WriteString(far, c.answer)
				far.Close()
			}()
			cl := &Client{Clock: clock.NewDriven(epoch),
				Dial: func(context.Context, string, string) (net.Conn, error) { return failingWrite{near}, nil }}
			o := await(t, inBackground(t.Context(), cl, uploadOf("POST", 1)))
			if !errors.Is(o.err, c.want) || (o.resp != nil) != strings.HasPrefix(c.answer, "HTTP") || o.ex.Written {
				t.Fatalf("Do = %+v, %+v, %v; want %v", o.resp, o.ex, o.err, c.want)
			}
		})
	}
}

// slowClose is a connection whose first Close returns only after the test allows it.
type slowClose struct {
	net.Conn
	closed  atomic.Bool
	allowed chan struct{}
}

func (c *slowClose) Close() error {
	err := c.Conn.Close()
	if !c.closed.Swap(true) {
		<-c.allowed
	}
	return err
}

// A tls.Conn tells its peer that it closes, and waits up to 5 seconds for a peer that does not read.
func TestDoDoesNotWaitForAPeerThatDoesNotRead(t *testing.T) {
	cert := selfSigned(t)
	for name, c := range map[string]struct {
		answer string
		size   int
		want   error
	}{
		"refused early":                   {refusal, 1 << 20, nil},
		"cancelled, the request all read": {"", 1, context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				near, far := net.Pipe()
				defer far.Close()
				go func() {
					conn := tls.Server(far, &tls.Config{Certificates: []tls.Certificate{cert}})
					r, err := ReadRequest(bufio.NewReaderSize(conn, 16))
					if err == nil && c.answer == "" {
						_, _ = io.ReadFull(r.Body, make([]byte, c.size))
					}
					_, _ = io.WriteString(conn, c.answer)
				}()
				cl := &Client{TLS: &tls.Config{InsecureSkipVerify: true}, // the peer's certificate is made for this test
					Dial: func(context.Context, string, string) (net.Conn, error) { return near, nil }}
				ctx, cancel := context.WithCancel(t.Context())
				began := time.Now()
				done := inBackground(ctx, cl, uploadOf("POST", c.size))
				synctest.Wait()
				cancel()
				if o := await(t, done); !errors.Is(o.err, c.want) || time.Since(began) != 0 {
					t.Errorf("Do = %+v, %v after %v; want %v at once", o.resp, o.err, time.Since(began), c.want)
				}
			})
		})
	}
}

func TestDoLeavesNoGoroutine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		near, far := net.Pipe()
		defer far.Close()
		conn := &slowClose{Conn: near, allowed: make(chan struct{})}
		c := &Client{Dial: func(context.Context, string, string) (net.Conn, error) { return conn, nil }}
		ctx, cancel := context.WithCancel(t.Context())
		done := inBackground(ctx, c, uploadOf("POST", 1))
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-done:
			t.Error("Do returned while a goroutine of its own still closed the connection")
		default:
		}
		close(conn.allowed)
		if o := await(t, done); !errors.Is(o.err, context.Canceled) {
			t.Errorf("Do = %v, want context.Canceled", o.err)
		}
	})
}
