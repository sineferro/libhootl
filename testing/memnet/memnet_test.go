// SPDX-License-Identifier: BSD-3-Clause

package memnet_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/testing/memnet"
)

func listen(t *testing.T, n *memnet.Network, addr string) net.Listener {
	t.Helper()
	l, err := n.Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

// joined are the two ends of a connection.
func joined(t *testing.T) (client, server net.Conn) {
	t.Helper()
	n := new(memnet.Network)
	l := listen(t, n, "a:0")
	took := make(chan net.Conn)
	go func() { c, _ := l.Accept(); took <- c }()
	client, err := n.Dial(t.Context(), "tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server = <-took
	t.Cleanup(func() { client.Close(); server.Close() })
	return client, server
}

func fails(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

func TestListen(t *testing.T) {
	n := new(memnet.Network)
	first, two := listen(t, n, "a:0"), listen(t, n, "a:2")
	third, elsewhere := listen(t, n, "a:0"), listen(t, n, "b:2")
	for l, want := range map[net.Listener]string{first: "a:1", two: "a:2", third: "a:3", elsewhere: "b:2"} {
		if got := l.Addr(); got.String() != want || got.Network() != "tcp" {
			t.Errorf("listens at %s of %s, want %s", got, got.Network(), want)
		}
	}
	_, err := n.Listen("a:2")
	fails(t, "a second listener", err, syscall.EADDRINUSE)
	two.Close()
	fails(t, "closed again", two.Close(), nil)
	again := listen(t, n, "a:2")
	two.Close()
	_, err = n.Listen("a:2")
	fails(t, "a listener beside one that took the place of another", err, syscall.EADDRINUSE)
	again.Close()
	_, err = again.Accept()
	fails(t, "accept once closed", err, net.ErrClosed)
	if _, err := n.Listen("a"); err == nil {
		t.Error("it listens without a port")
	}
}

func TestDial(t *testing.T) {
	t.Run("reaches the listener at its address", func(t *testing.T) {
		client, server := joined(t)
		go func() { _, _ = io.WriteString(client, "ping") }()
		b := make([]byte, 4)
		if _, err := io.ReadFull(server, b); err != nil || string(b) != "ping" {
			t.Errorf("read %q, %v", b, err)
		}
	})
	t.Run("is refused where nothing listens", func(t *testing.T) {
		n := new(memnet.Network)
		l := listen(t, n, "a:1")
		_, err := n.Dial(t.Context(), "tcp", "a:2")
		fails(t, "at another address", err, syscall.ECONNREFUSED)
		l.Close()
		_, err = n.Dial(t.Context(), "tcp", "a:1")
		fails(t, "once it is closed", err, syscall.ECONNREFUSED)
	})
	t.Run("waits until the listener accepts, is closed or the context ends", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := new(memnet.Network)
			l := listen(t, n, "a:1")
			ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
			defer cancel()
			_, err := n.Dial(ctx, "tcp", "a:1")
			fails(t, "once the context has ended", err, context.DeadlineExceeded)
			if want := "dial tcp a:1: context deadline exceeded"; err == nil || err.Error() != want {
				t.Errorf("it says %q, want %q", err, want)
			}
			ended := make(chan error)
			go func() { _, err := n.Dial(t.Context(), "tcp", "a:1"); ended <- err }()
			synctest.Wait()
			l.Close()
			fails(t, "once the listener is closed", <-ended, syscall.ECONNREFUSED)
		})
	})
	t.Run("does not connect for a context that has ended", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := new(memnet.Network)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			for range 50 { // it would be by chance
				l := listen(t, n, "a:0")
				go func() { _, _ = l.Accept() }()
				synctest.Wait()
				_, err := n.Dial(ctx, "tcp", l.Addr().String())
				fails(t, "a dial", err, context.Canceled)
				l.Close()
			}
		})
	})
}

func TestClose(t *testing.T) {
	for name, c := range map[string]struct {
		linger      []int
		read, write error
	}{
		"plain":                     {nil, io.EOF, syscall.EPIPE},
		"after SetLinger(0)":        {[]int{0}, syscall.ECONNRESET, syscall.ECONNRESET},
		"after SetLinger(0) and -1": {[]int{0, -1}, io.EOF, syscall.EPIPE},
	} {
		t.Run(name, func(t *testing.T) {
			client, server := joined(t)
			for _, sec := range c.linger {
				fails(t, "SetLinger", server.(interface{ SetLinger(int) error }).SetLinger(sec), nil)
			}
			server.Close()
			fails(t, "closed again", server.Close(), nil)
			_, err := client.Read(make([]byte, 1))
			fails(t, "a read at the far end", err, c.read)
			_, err = client.Write([]byte("x"))
			fails(t, "a write at the far end", err, c.write)
			_, err = server.Read(make([]byte, 1))
			fails(t, "a read at this end", err, net.ErrClosed)
			_, err = server.Write([]byte("x"))
			fails(t, "a write at this end", err, net.ErrClosed)
		})
	}
	t.Run("SetLinger after a close is too late", func(t *testing.T) {
		client, server := joined(t)
		server.Close()
		_ = server.(interface{ SetLinger(int) error }).SetLinger(0)
		server.Close()
		_, err := client.Read(make([]byte, 1))
		fails(t, "a read", err, io.EOF)
	})
	t.Run("a deadline is told as it is", func(t *testing.T) {
		client, _ := joined(t)
		fails(t, "SetDeadline", client.SetDeadline(time.Now().Add(-time.Second)), nil)
		_, err := client.Read(make([]byte, 1))
		fails(t, "a read", err, os.ErrDeadlineExceeded)
	})
}

func TestTwoServersInABubble(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, began := new(memnet.Network), time.Now()
		var all sync.WaitGroup
		defer all.Wait()
		transport := &http.Transport{DialContext: n.Dial}
		defer transport.CloseIdleConnections()
		for name, slow := range map[string]time.Duration{"a:80": time.Hour, "b:80": 2 * time.Hour} {
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				time.Sleep(slow)
				_, _ = io.WriteString(w, name)
			})}
			l := listen(t, n, name)
			all.Go(func() { _ = srv.Serve(l) })
			defer srv.Close()
		}
		for _, name := range []string{"a:80", "b:80"} {
			resp, err := (&http.Client{Transport: transport}).Get("http://" + name + "/")
			if err != nil {
				t.Fatal(err)
			}
			text, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || string(text) != name {
				t.Errorf("%s answers %q, %v", name, text, err)
			}
		}
		if took := time.Since(began); took != 3*time.Hour {
			t.Errorf("it took %v of the bubble's time, want 3h", took)
		}
	})
}
