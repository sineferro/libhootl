// SPDX-License-Identifier: BSD-3-Clause

package httpserver_test

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/net/httpserver"
	"github.com/sineferro/libhootl/net/listen"
	"github.com/sineferro/libhootl/net/tlscert"
	"github.com/sineferro/libhootl/net/unixsocket"
	"github.com/sineferro/libhootl/testing/await"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// pipes is a listener whose connections are net.Pipes. They work in a synctest bubble, and a write blocks until it is read.
type pipes struct {
	came   chan net.Conn
	failed chan error
	closed chan struct{}
	once   sync.Once
	wrap   func(net.Conn) net.Conn // the server's end, nil for as it is
	last   net.Conn                // comes just as the listener is closed, nil for none
	at     net.Addr                // nil for a unix socket's
}

func newPipes() *pipes {
	return &pipes{came: make(chan net.Conn), failed: make(chan error, 1), closed: make(chan struct{})}
}

func (p *pipes) Accept() (net.Conn, error) {
	select {
	case c := <-p.came:
		return c, nil
	case err := <-p.failed:
		return nil, err
	case <-p.closed:
		if c := p.last; c != nil {
			p.last = nil
			return c, nil
		}
		return nil, net.ErrClosed
	}
}

func (p *pipes) Close() error { p.once.Do(func() { close(p.closed) }); return nil }
func (p *pipes) Addr() net.Addr {
	return cmp.Or[net.Addr](p.at, &net.UnixAddr{Name: "pipes", Net: "unix"})
}

func (p *pipes) isClosed() bool {
	select {
	case <-p.closed:
		return true
	default:
		return false
	}
}

// client is the client's end of a connection. The server accepts it as soon as it has a free place.
type client struct {
	net.Conn
	r *bufio.Reader
}

func (p *pipes) dial() *client {
	mine, its := net.Pipe()
	if p.wrap != nil {
		its = p.wrap(its)
	}
	go func() {
		select {
		case p.came <- its:
		case <-p.closed:
			its.Close()
		}
	}()
	return &client{mine, bufio.NewReader(mine)}
}

func (c *client) send(text string) { go io.WriteString(c, text) }

func (c *client) get(path string) { c.send("GET " + path + " HTTP/1.1\r\nHost: x\r\n\r\n") }

// answer reads the next answer and returns its status and body.
func (c *client) answer() (int, string, error) {
	r, err := http.ReadResponse(c.r, nil)
	if err != nil {
		return 0, "", err
	}
	b, err := io.ReadAll(r.Body)
	return r.StatusCode, string(b), err
}

func (c *client) wants(t *testing.T, status int, body string) {
	t.Helper()
	if s, b, err := c.answer(); err != nil || s != status || b != body {
		t.Errorf("the answer is %d %q, %v; want %d %q", s, b, err, status, body)
	}
}

// gone fails the test unless the server closes the connection after d, without an answer.
func (c *client) gone(t *testing.T, d time.Duration) {
	t.Helper()
	began := time.Now()
	if s, b, err := c.answer(); err == nil {
		t.Errorf("there is an answer, %d %q", s, b)
	}
	if took := time.Since(began); took != d {
		t.Errorf("the connection ended after %v, want %v", took, d)
	}
}

// server is a running Serve over pipes, in a synctest bubble.
type server struct {
	*pipes
	end  context.CancelFunc
	over chan error
}

func serve(t *testing.T, c httpserver.Config, h http.HandlerFunc) *server {
	return serveAt(t, newPipes(), c, h)
}

func serveAt(t *testing.T, p *pipes, c httpserver.Config, h http.HandlerFunc) *server {
	t.Helper()
	ctx, end := context.WithCancel(t.Context())
	s := &server{p, end, make(chan error, 1)}
	c.Handler = h
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	go func() { s.over <- httpserver.Serve(ctx, p, c) }()
	return s
}

// returned reports whether Serve has returned once all goroutines are blocked.
func (s *server) returned() bool {
	synctest.Wait()
	select {
	case err := <-s.over:
		s.over <- err
		return true
	default:
		return false
	}
}

// ended fails the test unless Serve returns soon. It takes a moment, because net/http polls for idle connections.
func (s *server) ended(t *testing.T) {
	t.Helper()
	began := time.Now()
	if err := <-s.over; err != nil {
		t.Errorf("Serve = %v", err)
	}
	if took := time.Since(began); took >= time.Second {
		t.Errorf("Serve returned after %v", took)
	}
	if !s.isClosed() {
		t.Error("the listener is open")
	}
}

func hello(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello") }

const grace = 5 * time.Second

func TestOneCallAfterAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := serve(t, httpserver.Config{Grace: grace}, func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			io.WriteString(w, r.Method+r.URL.Path+string(b))
		})
		c := s.dial()
		c.get("/a")
		c.wants(t, 200, "GET/a")
		c.send("PUT /b HTTP/1.1\r\nHost: x\r\nContent-Length: 3\r\n\r\nabc")
		c.wants(t, 200, "PUT/babc")
		c.send("OPTIONS * HTTP/1.1\r\nHost: x\r\n\r\n") // net/http has an answer of its own, which asks nobody for a token
		c.wants(t, 200, "OPTIONS*")
		s.end()
		c.gone(t, 0)
		s.ended(t)
	})
}

// At the end, a running call sees its context end and may answer within the grace. Serve waits for it even after that.
func TestEnd(t *testing.T) {
	type call struct{ told, leave chan struct{} }
	start := func(t *testing.T, g time.Duration) (*server, *client, call) {
		at := call{make(chan struct{}), make(chan struct{})}
		s := serve(t, httpserver.Config{Grace: g}, func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
			close(at.told)
			<-at.leave
			io.WriteString(w, "late")
		})
		c := s.dial()
		c.get("/")
		synctest.Wait()
		s.end()
		<-at.told
		return s, c, at
	}
	t.Run("within the grace", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, c, at := start(t, grace)
			if s.returned() || !s.isClosed() {
				t.Errorf("Serve has returned: %v, and the listener is closed: %v", s.returned(), s.isClosed())
			}
			time.Sleep(grace - time.Second)
			close(at.leave)
			c.wants(t, 200, "late")
			s.ended(t)
		})
	})
	t.Run("past the grace", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, c, at := start(t, grace)
			c.gone(t, grace)
			time.Sleep(time.Hour)
			if s.returned() {
				t.Error("Serve has returned with a call under way")
			}
			close(at.leave)
			s.ended(t)
		})
	})
	t.Run("without a grace", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, c, at := start(t, 0)
			c.gone(t, 0)
			close(at.leave)
			s.ended(t)
		})
	})
}

// Serve does not wait for a client that has sent no request, or only a part of one.
func TestEndWithSilentClients(t *testing.T) {
	for name, sent := range map[string]string{"nothing": "", "a part of a question": "GET / HT"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := serve(t, httpserver.Config{Grace: grace}, hello)
				c := s.dial()
				c.send(sent)
				synctest.Wait()
				s.end()
				c.gone(t, 0)
				s.ended(t)
			})
		})
	}
}

func TestClientThatCameAsItEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPipes()
		mine, its := net.Pipe()
		p.last = its
		s := serveAt(t, p, httpserver.Config{Grace: grace}, hello)
		synctest.Wait()
		s.end()
		(&client{mine, bufio.NewReader(mine)}).gone(t, 0)
		s.ended(t)
	})
}

// deaf is a connection that can still be read after Close, like one whose request arrives at that very moment.
type deaf struct{ net.Conn }

func (deaf) Close() error { return nil }

func TestQuestionThatCameAsItEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPipes()
		p.wrap = func(c net.Conn) net.Conn { return deaf{c} }
		var log bytes.Buffer
		s := serveAt(t, p, httpserver.Config{Log: logTo(&log)}, func(http.ResponseWriter, *http.Request) {
			t.Error("it was asked")
		})
		c := s.dial()
		synctest.Wait()
		s.end()
		if s.returned() {
			t.Error("Serve has returned while a connection is still read")
		}
		c.get("/")
		s.ended(t)
		c.SetReadDeadline(time.Now().Add(time.Second)) // as nobody closes it
		if status, _, err := c.answer(); err == nil {
			t.Errorf("it is answered, %d", status)
		}
		if log.Len() > 0 {
			t.Errorf("the log has %q", &log)
		}
	})
}

func logTo(w io.Writer) *slog.Logger { return slog.New(slog.NewTextHandler(w, nil)) }

// slowLog blocks each write until the test lets it go on.
type slowLog struct{ came, leave chan struct{} }

func (l slowLog) Write(b []byte) (int, error) {
	l.came <- struct{}{}
	<-l.leave
	return len(b), nil
}

// Nothing is logged after Serve has returned, not even about a handshake that was cut off by the end.
func TestEndWaitsForTheLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		to := slowLog{make(chan struct{}), make(chan struct{})}
		s := serve(t, httpserver.Config{TLS: certificate(t), Log: logTo(to)}, hello)
		s.dial()
		synctest.Wait()
		s.end()
		<-to.came
		if s.returned() {
			t.Error("Serve has returned while the log is written")
		}
		close(to.leave)
		s.ended(t)
	})
}

func TestListenerThatFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := serve(t, httpserver.Config{Grace: grace}, func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
			io.WriteString(w, "ended")
		})
		c := s.dial()
		c.get("/")
		synctest.Wait()
		broken := errors.New("broken")
		s.failed <- broken
		c.wants(t, 200, "ended")
		if err := <-s.over; !errors.Is(err, broken) {
			t.Errorf("Serve = %v, want the listener's error", err)
		}
		if !s.isClosed() {
			t.Error("the listener is open")
		}
	})
}

func TestPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		s := serve(t, httpserver.Config{Log: logTo(&log), Grace: grace}, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/panic" {
				panic("a mistake")
			}
			hello(w, r)
		})
		c := s.dial()
		c.get("/panic")
		c.gone(t, 0)
		again := s.dial()
		again.get("/")
		again.wants(t, 200, "hello")
		s.end()
		s.ended(t)
		if !strings.Contains(log.String(), "a mistake") {
			t.Errorf("the log has %q", &log)
		}
	})
}

func TestTooManyClients(t *testing.T) {
	t.Run("by default", func(t *testing.T) { tooMany(t, httpserver.Config{}, 64) })
	t.Run("as configured", func(t *testing.T) { tooMany(t, httpserver.Config{Clients: 3}, 3) })
}

func tooMany(t *testing.T, c httpserver.Config, most int) {
	synctest.Test(t, func(t *testing.T) {
		var asked sync.Map
		s := serve(t, c, func(_ http.ResponseWriter, r *http.Request) {
			asked.Store(r, nil)
			<-r.Context().Done()
		})
		count := func() (n int) {
			synctest.Wait()
			asked.Range(func(any, any) bool { n++; return true })
			return n
		}
		all := make([]*client, most+2)
		for i := range all {
			all[i] = s.dial()
			all[i].get("/")
		}
		if n := count(); n != most {
			t.Errorf("%d are served at once, want %d", n, most)
		}
		for _, c := range all {
			c.Close() // some of them wait, and one of those has a place as soon as another has left
		}
		if n := count(); n < most {
			t.Errorf("%d were served", n)
		}
		last := s.dial()
		before := count()
		last.get("/")
		if n := count(); n != before+1 {
			t.Error("one that came once all had left was not served")
		}
		s.end()
		s.ended(t)
	})
}

// A full server is logged once, and again only after half of the places were free.
func TestFullIsLoggedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		s := serve(t, httpserver.Config{Clients: 4, Log: logTo(&log)}, hello)
		var all []*client
		come := func() {
			c := s.dial()
			c.get("/")
			c.wants(t, 200, "hello")
			all = append(all, c)
		}
		leave := func() {
			all[0].Close()
			all = all[1:]
		}
		told := func(when string, want int) {
			t.Helper()
			synctest.Wait()
			if n := strings.Count(log.String(), "no place left"); n != want {
				t.Errorf("%s, the log has told it %d times, want %d:\n%s", when, n, want, &log)
			}
		}
		come()
		come()
		come()
		told("with a place left", 0)
		come()
		told("with none left", 1)
		leave()
		synctest.Wait()
		come()
		told("after one free place", 1)
		leave()
		leave()
		synctest.Wait()
		come()
		come()
		told("after half of the places were free", 2)
		for range 3 {
			leave()
			synctest.Wait()
			come()
		}
		told("after one free place again and again", 2)
		for _, c := range all {
			c.Close()
		}
		s.end()
		s.ended(t)
	})
}

// A handler that panics makes the server log.
func TestWithoutALog(t *testing.T) {
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(logTo(&log))
	defer slog.SetDefault(before)
	synctest.Test(t, func(t *testing.T) {
		p, over := newPipes(), make(chan error, 1)
		ctx, end := context.WithCancel(t.Context())
		go func() {
			over <- httpserver.Serve(ctx, p, httpserver.Config{
				Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("a mistake") })})
		}()
		s := &server{p, end, over}
		c := s.dial()
		c.get("/")
		c.gone(t, 0)
		s.end()
		s.ended(t)
	})
	if log.Len() > 0 {
		t.Errorf("without a logger, the server uses the default one: %s", &log)
	}
}

// The reason of a failure may quote what the client sent, which can be long.
func TestReasonIsCut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		secured := &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return nil, errors.New(strings.Repeat("a", 1000))
		}}
		s := serve(t, httpserver.Config{TLS: secured, Log: logTo(&log)}, hello)
		if err := tls.Client(s.dial(), &tls.Config{InsecureSkipVerify: true}).Handshake(); err == nil {
			t.Error("the handshake succeeds")
		}
		synctest.Wait()
		if n := strings.Count(log.String(), "a"); n < 290 || n > 350 {
			t.Errorf("the log has the letter %d times, want 300 and a few: %s", n, &log)
		}
		s.end()
		s.ended(t)
	})
}

// More clients than there are places wait for events, and each asks again as soon as it has an answer. Even then, an ordinary
// call is answered at once.
func TestCallsThatWaitLeavePlaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var waits atomic.Int32
		s := serve(t, httpserver.Config{Clients: 4}, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/events" {
				hello(w, r)
				return
			}
			done, ok := httpserver.MayWait(r.Context())
			defer done()
			if !ok {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			waits.Add(1)
			defer waits.Add(-1)
			select {
			case <-r.Context().Done():
			case <-time.After(time.Minute):
			}
		})
		stop := make(chan struct{})
		var pollers sync.WaitGroup
		for range 6 {
			pollers.Go(func() {
				var c *client
				for {
					select {
					case <-stop:
						if c != nil {
							c.Close()
						}
						return
					default:
					}
					if c == nil {
						c = s.dial()
					}
					c.get("/events")
					switch status, _, err := c.answer(); {
					case err != nil: // the server has closed it, and this client comes back at once
						c.Close()
						c = nil
					case status != 200:
						time.Sleep(time.Second)
					}
				}
			})
		}
		for range 10 {
			time.Sleep(33 * time.Second)
			synctest.Wait()
			if n := waits.Load(); n != 2 {
				t.Errorf("%d calls wait, want half of the places", n)
			}
			began := time.Now()
			c := s.dial()
			c.get("/")
			c.wants(t, 200, "hello")
			c.Close()
			if took := time.Since(began); took != 0 {
				t.Errorf("an ordinary call took %v", took)
			}
		}
		close(stop)
		s.end()
		s.ended(t)
		pollers.Wait()
	})
}

// A handler that has hijacked its connection may close it twice. That frees only one place.
func TestPlaceIsFreedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		s := serve(t, httpserver.Config{Clients: 2, Log: logTo(&log)}, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" {
				hello(w, r)
				return
			}
			c, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			c.Close()
			c.Close()
		})
		c := s.dial()
		c.get("/hijack")
		c.gone(t, 0)
		for range 2 {
			c := s.dial()
			defer c.Close()
			c.get("/")
			c.wants(t, 200, "hello")
		}
		if !strings.Contains(log.String(), "no place left") {
			t.Error("two connections are open, and the server does not take itself for full")
		}
		s.end()
		s.ended(t)
	})
}

func TestMayWaitElsewhere(t *testing.T) {
	done, ok := httpserver.MayWait(t.Context())
	if done(); !ok {
		t.Error("a handler outside of Serve may not wait")
	}
}

func TestPlainText(t *testing.T) {
	any4, this := &net.TCPAddr{IP: net.IPv4zero, Port: 80}, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	for name, c := range map[string]struct {
		at      net.Addr
		config  httpserver.Config
		refused bool
	}{
		"others reach it":                      {any4, httpserver.Config{}, true},
		"others reach it, and there is TLS":    {any4, httpserver.Config{TLS: certificate(t)}, false},
		"others reach it, and are meant to":    {any4, httpserver.Config{PlainText: true}, false},
		"this computer alone reaches it":       {this, httpserver.Config{}, false},
		"it is a socket":                       {&net.UnixAddr{Name: "relative", Net: "unix"}, httpserver.Config{}, false},
		"its address is of a kind of its own":  {named("bus"), httpserver.Config{}, true},
		"its address is a name for this one's": {named("localhost:80"), httpserver.Config{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, end := context.WithCancel(t.Context())
			end()
			p := newPipes()
			p.at, c.config.Handler = c.at, http.HandlerFunc(hello)
			err := httpserver.Serve(ctx, p, c.config)
			if errors.Is(err, listen.ErrPublic) != c.refused || !c.refused && err != nil || !p.isClosed() {
				t.Errorf("Serve = %v, and the listener is closed: %v; want it refused: %v", err, p.isClosed(), c.refused)
			}
		})
	}
}

type named string

func (named) Network() string  { return "tcp" }
func (n named) String() string { return string(n) }

// Clients that only connect and leave are not logged. A client that fails again and again is logged once.
func TestHandshakesThatFail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		s := serve(t, httpserver.Config{TLS: certificate(t), Log: logTo(&log)}, hello)
		for range 3 {
			s.dial().Close()
		}
		synctest.Wait()
		if log.Len() > 0 {
			t.Errorf("clients that only came and left are in the log: %q", &log)
		}
		for range 3 {
			c := s.dial()
			c.get("/")    // in plain text
			io.ReadAll(c) //nolint:errcheck // until it is closed
			c.Close()
		}
		synctest.Wait()
		if n := strings.Count(log.String(), "a TLS handshake failed"); n != 1 {
			t.Errorf("the log tells of %d failures of one client, want 1: %q", n, &log)
		}
		s.end()
		s.ended(t)
	})
}

// A client that hangs loses its place after a while. A call that only takes long is not cut off.
func TestLimits(t *testing.T) {
	const post = "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\n\r\n"
	limits := func(name string, h http.HandlerFunc, f func(t *testing.T, s *server, c *client)) {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := serve(t, httpserver.Config{}, h)
				c := s.dial()
				f(t, s, c)
				s.end()
				<-s.over
				c.Close()
				time.Sleep(2 * time.Second) // until what the client still sends has failed
			})
		})
	}
	limits("one that asks nothing", hello, func(t *testing.T, _ *server, c *client) { c.gone(t, 10*time.Second) })
	limits("one that never comes to its question's end", hello, func(t *testing.T, _ *server, c *client) {
		go func() {
			io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\n")
			for {
				if _, err := io.WriteString(c, "a: b\r\n"); err != nil {
					return
				}
				time.Sleep(time.Second)
			}
		}()
		c.gone(t, 10*time.Second)
	})
	limits("one that asks at length", hello, func(t *testing.T, _ *server, c *client) {
		go func() {
			io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\na: "+strings.Repeat("a", 80<<10)+"\r\n\r\n")
		}()
		if status, _, err := c.answer(); status != http.StatusRequestHeaderFieldsTooLarge {
			t.Errorf("it is answered with %d, %v", status, err)
		}
	})
	limits("one that asks nothing more", hello, func(t *testing.T, _ *server, c *client) {
		c.get("/")
		c.wants(t, 200, "hello")
		c.gone(t, 30*time.Second)
	})
	var why error
	limits("one that never comes to its body's end", func(_ http.ResponseWriter, r *http.Request) {
		_, why = io.ReadAll(r.Body)
		panic(http.ErrAbortHandler)
	}, func(t *testing.T, _ *server, c *client) {
		c.send(post + "abc")
		c.gone(t, time.Minute)
		synctest.Wait()
		if !errors.Is(why, os.ErrDeadlineExceeded) {
			t.Errorf("the body ends with %v", why)
		}
	})
	limits("one whose body nobody reads", hello, func(t *testing.T, _ *server, c *client) {
		began := time.Now()
		c.send(post + "abc")
		c.wants(t, 200, "hello")
		if _, _, err := c.answer(); err == nil {
			t.Error("there is another answer")
		}
		if took := time.Since(began); took > time.Minute+time.Second {
			t.Errorf("the connection ended after %v", took)
		}
	})
	long := func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
			io.WriteString(w, "told to end")
		case <-time.After(time.Hour):
			io.WriteString(w, "done")
		}
	}
	limits("a call that takes long", long, func(t *testing.T, _ *server, c *client) {
		c.get("/")
		c.wants(t, 200, "done")
	})
	limits("a call with a body that takes long", long, func(t *testing.T, _ *server, c *client) {
		c.send(post + "0123456789")
		c.wants(t, 200, "done")
	})
	var began, left time.Time
	limits("a client that left", func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		left = time.Now()
	}, func(t *testing.T, _ *server, c *client) {
		c.get("/")
		synctest.Wait()
		began = time.Now()
		c.Close()
		synctest.Wait()
		if !left.Equal(began) {
			t.Error("its call was not told")
		}
	})
	var stuck time.Duration
	const size = 1 << 20
	answer := func(w http.ResponseWriter, _ *http.Request) {
		began := time.Now()
		w.Header().Set("Content-Length", "1048576")
		_, why = w.Write(make([]byte, size))
		stuck = time.Since(began)
	}
	limits("one that does not read", answer, func(t *testing.T, _ *server, c *client) {
		c.get("/")
		time.Sleep(time.Hour)
		synctest.Wait()
		if why == nil || stuck != time.Minute {
			t.Errorf("the write took %v and gave %v", stuck, why)
		}
	})
	limits("one that reads slowly", answer, func(t *testing.T, _ *server, c *client) {
		c.get("/")
		r, err := http.ReadResponse(c.r, nil)
		must(t, err)
		n := 0
		for b := make([]byte, 16<<10); ; time.Sleep(5 * time.Second) {
			m, err := io.ReadFull(r.Body, b)
			if n += m; err != nil {
				break
			}
		}
		synctest.Wait()
		if n != size || why != nil || stuck < 4*time.Minute {
			t.Errorf("it has %d bytes, of a write that took %v and gave %v", n, stuck, why)
		}
	})
	limits("a call that wants less time", func(w http.ResponseWriter, _ *http.Request) {
		must(t, http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Second)))
		answer(w, nil)
	}, func(t *testing.T, _ *server, c *client) {
		c.get("/")
		time.Sleep(time.Hour)
		synctest.Wait()
		if why == nil || stuck != time.Second {
			t.Errorf("the write took %v and gave %v", stuck, why)
		}
	})
}

type reset struct{ net.Conn }

func (reset) Write([]byte) (int, error) { return 0, syscall.EPIPE }

// Only a write that got no time is tried again.
func TestWriteThatFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPipes()
		p.wrap = func(c net.Conn) net.Conn { return reset{c} }
		wrote := make(chan error, 1)
		s := serveAt(t, p, httpserver.Config{}, func(w http.ResponseWriter, _ *http.Request) {
			_, err := w.Write(make([]byte, 1<<20))
			wrote <- err
		})
		c := s.dial()
		defer c.Close()
		c.get("/")
		if err := <-wrote; !errors.Is(err, syscall.EPIPE) {
			t.Errorf("the write gives %v", err)
		}
		s.end()
		s.ended(t)
	})
}

// watched is a listener that tells when a write to a client has got nothing through, and when one has again after that.
type watched struct {
	net.Listener
	full, on chan struct{}
}

func (l watched) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	return &watchedConn{Conn: c, l: l}, err
}

type watchedConn struct {
	net.Conn
	l         watched
	full, met bool
}

func (c *watchedConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	switch {
	case n == 0 && !c.full:
		c.full = true
		close(c.l.full)
	case n > 0 && c.full && !c.met:
		c.met = true
		close(c.l.on)
	}
	return n, err
}

// The buffers of real sockets hold megabytes. The server must notice a client that has read only a small part of them, because
// a slow one would otherwise count as stuck.
func TestSlowReaderOfARealSocket(t *testing.T) {
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	l := watched{tcp, make(chan struct{}), make(chan struct{})}
	ctx, end := context.WithCancel(t.Context())
	defer end()
	over := make(chan error, 1)
	endless := func(w http.ResponseWriter, _ *http.Request) {
		for b := make([]byte, 64<<10); ; {
			if _, err := w.Write(b); err != nil {
				return
			}
		}
	}
	go func() { over <- httpserver.Serve(ctx, l, httpserver.Config{Handler: http.HandlerFunc(endless)}) }()
	c, err := net.Dial("tcp", tcp.Addr().String())
	must(t, err)
	defer c.Close()
	_, err = io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
	must(t, err)
	await.Within(t, l.full, "the buffers to be full")
	_, err = io.CopyN(io.Discard, c, 384<<10)
	must(t, err)
	await.Within(t, l.on, "the server to write more")
	end()
	must(t, await.Within(t, over, "the end of Serve"))
}

// halves is a listener whose connections tell of the end of their own half, and of their close.
type halves struct {
	net.Listener
	told chan string
}

type half struct {
	*net.TCPConn
	told chan string
}

func (l halves) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return half{c.(*net.TCPConn), l.told}, nil
}

func (h half) CloseWrite() error { h.told <- "its half"; return h.TCPConn.CloseWrite() }
func (h half) Close() error      { h.told <- "all"; return h.TCPConn.Close() }

// What a client still sends when it is refused is on its way as the server closes. A connection that is closed with something
// unread is reset, so the server ends its own half first.
func TestRefusalIsNoReset(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	told := make(chan string, 9)
	go httpserver.Serve(t.Context(), halves{l, told}, httpserver.Config{Handler: http.HandlerFunc(hello)})
	c, err := net.Dial("tcp", l.Addr().String())
	must(t, err)
	defer c.Close()
	go io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\na: "+strings.Repeat("a", 300<<10)+"\r\n\r\n")
	for _, want := range []string{"its half", "all"} {
		if got := await.Within(t, told, "the server to end the connection"); got != want {
			t.Errorf("the server closes %s, want %s", got, want)
		}
	}
}

// A deadline that a handler sets holds for its own call only. Net/http itself does not reset it before the next call.
func TestDeadlineOfOneCall(t *testing.T) {
	for name, config := range map[string]bool{"plain text": false, "TLS": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var c httpserver.Config
				if config {
					c.TLS = certificate(t)
				}
				s := serve(t, c, func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/short" {
						must(t, http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Second)))
					}
					hello(w, r)
				})
				raw := s.dial()
				defer raw.Close()
				asks := raw
				if config {
					over := tls.Client(raw, &tls.Config{InsecureSkipVerify: true})
					asks = &client{over, bufio.NewReader(over)}
				}
				asks.get("/short")
				asks.wants(t, 200, "hello")
				time.Sleep(2 * time.Second)
				asks.get("/")
				asks.wants(t, 200, "hello")
				raw.Close()
				s.end()
				s.ended(t)
			})
		})
	}
}

func certificate(t *testing.T) *tls.Config {
	t.Helper()
	pair, err := tlscert.SelfSigned(x509.Certificate{NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)})
	must(t, err)
	return &tls.Config{Certificates: []tls.Certificate{pair}}
}

// The handshake has a time limit, and HTTP/2 is not offered.
func TestTLS(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := serve(t, httpserver.Config{TLS: certificate(t), Grace: grace}, func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, r.Proto)
		})
		raw := s.dial()
		c := tls.Client(raw, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2", "http/1.1"}})
		over := &client{c, bufio.NewReader(c)}
		over.get("/")
		over.wants(t, 200, "HTTP/1.1")
		raw.Close()
		s.dial().gone(t, 10*time.Second)
		s.end()
		s.ended(t)
	})
}

func TestUnixSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "hs") // short enough for a socket's path
	must(t, err)
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s")
	l, err := unixsocket.Listen(path)
	must(t, err)
	ctx, end := context.WithCancel(t.Context())
	defer end()
	over := make(chan error, 1)
	go func() {
		over <- httpserver.Serve(ctx, l, httpserver.Config{Handler: http.HandlerFunc(hello), Grace: grace})
	}()
	c, err := net.Dial("unix", path)
	must(t, err)
	defer c.Close()
	asks := &client{c, bufio.NewReader(c)}
	asks.get("/")
	asks.wants(t, 200, "hello")
	end()
	must(t, <-over)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket is there still: %v", err)
	}
}

// If the context has already ended, Serve returns at once and still closes the listener.
func TestEndedBefore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, end := context.WithCancel(t.Context())
		end()
		for _, c := range []httpserver.Config{{}, {TLS: certificate(t)}} {
			p := newPipes()
			c.Handler = http.HandlerFunc(hello)
			if err := httpserver.Serve(ctx, p, c); err != nil || !p.isClosed() {
				t.Errorf("Serve = %v, and the listener is closed: %v", err, p.isClosed())
			}
		}
	})
}

func TestTLSWithoutACertificate(t *testing.T) {
	p := newPipes()
	if err := httpserver.Serve(t.Context(), p, httpserver.Config{TLS: new(tls.Config)}); err == nil || !p.isClosed() {
		t.Errorf("Serve = %v, and the listener is closed: %v", err, p.isClosed())
	}
}

func TestConnectionThatIsTakenOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := serve(t, httpserver.Config{Grace: grace}, func(w http.ResponseWriter, _ *http.Request) {
			control := http.NewResponseController(w)
			control.SetWriteDeadline(time.Now().Add(time.Second)) // which ends with the takeover
			c, _, err := control.Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			time.Sleep(2 * time.Second)
			io.WriteString(c, "mine")
			c.Close()
		})
		c := s.dial()
		c.get("/")
		if b, err := io.ReadAll(c); string(b) != "mine" || err != nil {
			t.Errorf("the client has %q, %v", b, err)
		}
		s.end()
		s.ended(t)
	})
}
