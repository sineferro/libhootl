// SPDX-License-Identifier: BSD-3-Clause

// Package httpserver serves a small HTTP API inside a program that does other work too.
//
// Serve runs until its context ends, and leaves no goroutine or connection behind. It limits the number of connections and the
// time that a client may keep one without using it, so that clients which hang do not shut out the others.
package httpserver

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/net/listen"
)

const (
	defaultClients = 64
	maxHeader      = 64 << 10
	headerIn       = 10 * time.Second // the TLS handshake has the same limit
	readIn         = time.Minute      // header and body. It does not end a call that takes longer
	idleFor        = 30 * time.Second // short, because an idle connection keeps its place
	stuckFor       = time.Minute      // while the client reads nothing of its answer
	tryEach        = time.Second      // see conn.Write
)

// Config says what to serve, and how.
type Config struct {
	Handler http.Handler
	TLS     *tls.Config // nil for plain text

	// PlainText allows plain text at an address that other computers can reach. Without it, Serve refuses such a listener.
	PlainText bool

	Clients int           // how many connections may be open at a time, 0 for 64
	Log     *slog.Logger  // nil to log nothing
	Grace   time.Duration // how long running calls may still answer after the context has ended
}

// Serve answers HTTP requests at l until ctx ends. It then returns nil. If l fails first, Serve returns that error. Serve always
// closes l.
//
// Panics of the handler and failures of clients are only logged, so without Config.Log nobody hears of them.
//
// If Config.TLS is nil and other computers can reach l, Serve returns an error that wraps listen.ErrPublic, unless
// Config.PlainText is set. A listener that does TLS by itself counts as plain text: put its configuration in Config.TLS instead.
//
// When ctx ends, the context of every running request ends too. The calls then have Config.Grace to answer. After that, Serve
// closes their connections and waits for the handlers to return, so a handler that ignores its context blocks Serve. Serve does
// not wait for a handler that has hijacked its connection.
//
// A call may take as long as it needs, and needs no deadline. These limits hold for every client:
//   - 10 seconds for the TLS handshake, and 10 for the header of a request, which may have 64 KiB
//   - a minute for the whole request with its body
//   - a minute without reading any of the answer. Systems report reading only in steps, of 100 KB or more, so a client that reads
//     less than about 10 KB a second may be cut off too
//   - 30 seconds without a request on an open connection
//
// Above Config.Clients connections, a new client waits until one closes. Serve logs a warning when the last place is taken. It
// logs the next one only after half of the places were free. A handler that waits for an event asks MayWait first.
//
// Serve speaks only HTTP/1.1, so a connection has one call at a time. If a handler panics, Serve logs it, closes that connection
// and goes on.
func Serve(ctx context.Context, l net.Listener, c Config) error {
	defer l.Close()
	if c.TLS == nil && !c.PlainText && public(l.Addr()) {
		return fmt.Errorf("%s: %w, and there is no TLS", l.Addr(), listen.ErrPublic)
	}
	calls, cancel := context.WithCancel(ctx)
	defer cancel()
	most, to := cmp.Or(c.Clients, defaultClients), cmp.Or(c.Log, slog.New(slog.DiscardHandler))
	s := &connections{silent: map[net.Conn]struct{}{}}
	srv := &http.Server{
		Handler: sharing(c.Handler, most/2), TLSConfig: c.TLS, ErrorLog: log.New(&failures{log: to}, "", 0),
		ConnState: s.follow, Protocols: new(http.Protocols),
		BaseContext:    func(net.Listener) context.Context { return calls },
		MaxHeaderBytes: maxHeader, ReadHeaderTimeout: headerIn, ReadTimeout: readIn, IdleTimeout: idleFor,
		DisableGeneralOptionsHandler: true, // it would answer clients that have no token
	}
	srv.Protocols.SetHTTP1(true)
	serve := srv.Serve
	if c.TLS != nil {
		serve = func(l net.Listener) error { return srv.ServeTLS(l, "", "") }
	}
	var err error
	served, failed := make(chan struct{}), false
	go func() {
		defer close(served)
		err = serve(newListener(l, most, to))
	}()
	select {
	case <-served:
		failed = true
	case <-ctx.Done():
	}
	cancel()
	s.hangUp()
	limited, over := context.WithTimeout(context.Background(), c.Grace)
	defer over()
	if srv.Shutdown(limited) != nil {
		srv.Close()
	}
	<-served
	s.open.Wait()
	if !failed {
		return nil // err only says that the server was closed
	}
	return err
}

// public reports whether other computers may reach a listener's address. An address that cannot be read counts as public.
func public(a net.Addr) bool { return a.Network() != "unix" && !listen.Local(a.String()) }

type connections struct {
	open sync.WaitGroup // one for each connection, until its goroutine and so its call has ended

	mu     sync.Mutex
	ending bool
	silent map[net.Conn]struct{} // have sent no request yet
}

// follow is the server's ConnState hook. Net/http calls it with StateClosed at the very end of a connection's goroutine.
func (s *connections) follow(c net.Conn, state http.ConnState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch state {
	case http.StateNew:
		s.open.Add(1)
		if s.silent[c] = struct{}{}; s.ending {
			c.Close()
		}
	case http.StateActive:
		delete(s.silent, c)
	case http.StateClosed, http.StateHijacked:
		delete(s.silent, c)
		s.open.Done()
	}
}

// hangUp closes the connections that have sent no request. Shutdown would wait for them as if they had a running call.
func (s *connections) hangUp() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ending = true
	for c := range s.silent {
		c.Close()
	}
}

// listener accepts a connection only when there is a place for it, and logs when there is none left.
type listener struct {
	net.Listener
	log    *slog.Logger
	places chan struct{} // has one for each open connection, and one for that which Accept waits for
	closed chan struct{}
	end    func() // closes closed

	mu   sync.Mutex
	open int
	told bool // that it is full, and it has not been half empty since
}

func newListener(l net.Listener, most int, log *slog.Logger) *listener {
	closed := make(chan struct{})
	return &listener{Listener: l, log: log, places: make(chan struct{}, most), closed: closed,
		end: sync.OnceFunc(func() { close(closed) })}
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case l.places <- struct{}{}:
	case <-l.closed:
		return nil, net.ErrClosed
	}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.places
		return nil, err
	}
	l.mu.Lock()
	l.open++
	tell := l.open >= cap(l.places) && !l.told
	l.told = l.told || tell
	l.mu.Unlock()
	if tell {
		l.log.Warn("the HTTP server has no place left: new clients wait until a connection closes",
			"connections", cap(l.places))
	}
	return &conn{Conn: c, leave: sync.OnceFunc(l.left)}, nil
}

func (l *listener) Close() error {
	l.end()
	return l.Listener.Close()
}

// left counts the place as free before a waiting client can have it, so that the count is never too high.
func (l *listener) left() {
	l.mu.Lock()
	if l.open--; l.open <= cap(l.places)/2 {
		l.told = false // at each free place, a busy server would log without end
	}
	l.mu.Unlock()
	<-l.places
}

// conn ends a write if the client reads nothing for a while. The WriteTimeout of net/http cannot do that: it limits the whole
// answer, so every slow call and every long answer would have to extend it.
type conn struct {
	net.Conn
	leave func() // gives its place back, once

	mu    sync.Mutex
	until time.Time // the write deadline that net/http or a handler has set, zero for none
}

func (c *conn) Close() error {
	defer c.leave()
	return c.Conn.Close()
}

// CloseWrite is what net/http looks for when it refuses a request that it has not read to its end. The client then reads the
// refusal and an end, where a connection closed at once is reset.
func (c *conn) CloseWrite() error {
	if half, has := c.Conn.(interface{ CloseWrite() error }); has {
		return half.CloseWrite()
	}
	return errors.ErrUnsupported
}

func (c *conn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.until = t
	return c.Conn.SetWriteDeadline(t)
}

func (c *conn) SetDeadline(t time.Time) error {
	return errors.Join(c.SetReadDeadline(t), c.SetWriteDeadline(t))
}

// more sets the deadline for the next try to write, which is at most stuck. It reports whether the deadline is the one that
// net/http or a handler has set.
func (c *conn) more(stuck time.Time) (final bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := clock.Real().Now().Add(tryEach)
	if t.After(stuck) {
		t = stuck
	}
	if final = !c.until.IsZero() && c.until.Before(t); final {
		t = c.until
	}
	return final, c.Conn.SetWriteDeadline(t)
}

// Write tries again each second, because Linux wakes a blocked write only once a third of the send buffer is free. That can be
// more than a megabyte, which a slow client does not read within a minute. A new try succeeds as soon as anything is free.
func (c *conn) Write(b []byte) (n int, err error) {
	const piece = 16 << 10
	stuck := clock.Real().Now().Add(stuckFor)
	for {
		final, err := c.more(stuck)
		if err != nil {
			return n, err
		}
		m, err := c.Conn.Write(b[n:min(n+piece, len(b))])
		n += m
		now := clock.Real().Now()
		if m > 0 {
			stuck = now.Add(stuckFor)
		}
		again := errors.Is(err, os.ErrDeadlineExceeded) && !final && now.Before(stuck)
		if n == len(b) || err != nil && !again {
			return n, err
		}
	}
}
