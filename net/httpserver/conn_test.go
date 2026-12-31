// SPDX-License-Identifier: BSD-3-Clause

package httpserver

import (
	"net"
	"testing"
)

type closes struct {
	net.Conn
	f func()
}

func (c closes) Close() error { c.f(); return nil }

// A client that waits for the place is accepted only once the connection is closed, and the place is counted as free by then.
// Otherwise more connections than Clients would be open for a moment, or the log would say that the server is full although it is
// not.
func TestPlaceIsFreeLast(t *testing.T) {
	l := newListener(nil, 1, nil)
	l.places <- struct{}{}
	l.open = 1
	l.mu.Lock() // so that the count waits
	closed := make(chan struct{})
	c := &conn{leave: l.left, Conn: closes{f: func() {
		if len(l.places) != 1 {
			t.Error("the place is free before the connection is closed")
		}
		close(closed)
	}}}
	done := make(chan struct{})
	go func() { defer close(done); c.Close() }()
	<-closed
	if len(l.places) != 1 {
		t.Error("the place is free before it is counted so")
	}
	l.mu.Unlock()
	<-done
	if l.open != 0 || len(l.places) != 0 {
		t.Errorf("%d are open and %d places taken", l.open, len(l.places))
	}
}
