// SPDX-License-Identifier: BSD-3-Clause

// Package memnet is a network in memory for tests in a bubble of testing/synctest. A goroutine that waits for a real socket would
// keep the time of the bubble from moving.
//
// Use it for code that listens and dials itself, for several servers, and for connections that are refused or reset. If the test
// only needs an HTTP handler, use httptest.NewTestServer, whose network is in memory too.
package memnet

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
)

// Network is a separate network. The zero value is ready to use. It is safe for concurrent use.
//
// Its errors are those of TCP: a dial to an address without a listener is refused, only one listener can have an address at a
// time, and a connection that was reset says so. Two things are different from TCP. Nothing is buffered, so a write waits until
// the other end reads. And Close resets a connection only after SetLinger(0), while TCP also does so when there are unread bytes.
type Network struct {
	mu        sync.Mutex
	listeners map[string]*listener
	ports     int
}

// Listen listens at addr, a host:port. Port 0 means the next free port. If another listener has the address, the error is
// EADDRINUSE.
func (n *Network) Listen(addr string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for port == "0" {
		n.ports++
		if next := net.JoinHostPort(host, strconv.Itoa(n.ports)); n.listeners[next] == nil {
			addr, port = next, ""
		}
	}
	if n.listeners[addr] != nil {
		return nil, &net.OpError{Op: "listen", Net: "tcp", Addr: address(addr),
			Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	}
	if n.listeners == nil {
		n.listeners = map[string]*listener{}
	}
	l := &listener{of: n, addr: address(addr), conns: make(chan net.Conn), done: make(chan struct{})}
	n.listeners[addr] = l
	return l, nil
}

// Dial connects to the listener at addr. It returns when the listener accepts the connection. If there is no listener, or it is
// closed first, the error is ECONNREFUSED. If ctx ends first, it is the error of ctx. Dial has the signature of
// http.Transport.DialContext. It uses network only in the text of errors.
func (n *Network) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	fails := func(err error) error { return &net.OpError{Op: "dial", Net: network, Addr: address(addr), Err: err} }
	refused := fails(os.NewSyscallError("connect", syscall.ECONNREFUSED))
	if err := ctx.Err(); err != nil {
		return nil, fails(err)
	}
	n.mu.Lock()
	l := n.listeners[addr]
	n.mu.Unlock()
	if l == nil {
		return nil, refused
	}
	ours, theirs := net.Pipe()
	client, server := &conn{Conn: ours}, &conn{Conn: theirs}
	client.far, server.far = server, client
	select {
	case l.conns <- server:
		return client, nil
	case <-l.done:
		return nil, refused
	case <-ctx.Done():
		return nil, fails(ctx.Err())
	}
}

type listener struct {
	of    *Network
	addr  address
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, &net.OpError{Op: "accept", Net: "tcp", Addr: l.addr, Err: net.ErrClosed}
	}
}

func (l *listener) Close() error {
	l.once.Do(func() {
		l.of.mu.Lock()
		defer l.of.mu.Unlock()
		delete(l.of.listeners, string(l.addr))
		close(l.done)
	})
	return nil
}

func (l *listener) Addr() net.Addr { return l.addr }

type address string

func (address) Network() string  { return "tcp" }
func (a address) String() string { return string(a) }

type conn struct {
	net.Conn
	far    *conn
	linger atomic.Bool // the next close is a reset
	once   sync.Once
	closed atomic.Bool
	reset  atomic.Bool // by this end
}

// SetLinger(0) makes the next Close reset the connection, as for a net.TCPConn.
func (c *conn) SetLinger(sec int) error {
	c.linger.Store(sec == 0)
	return nil
}

func (c *conn) Close() error {
	c.once.Do(func() {
		c.reset.Store(c.linger.Load())
		c.closed.Store(true)
	})
	return c.Conn.Close()
}

func (c *conn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	return n, c.failed("read", err)
}

func (c *conn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	return n, c.failed("write", err)
}

// failed turns an error of a pipe, which says only that one end is closed, into the error that TCP gives.
func (c *conn) failed(op string, err error) error {
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
		return err
	}
	switch {
	case c.closed.Load():
		err = net.ErrClosed
	case c.far.reset.Load():
		err = os.NewSyscallError(op, syscall.ECONNRESET)
	case op == "write":
		err = os.NewSyscallError(op, syscall.EPIPE)
	default:
		return err
	}
	return &net.OpError{Op: op, Net: "tcp", Err: err}
}
