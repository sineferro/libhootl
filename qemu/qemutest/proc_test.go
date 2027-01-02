// SPDX-License-Identifier: BSD-3-Clause

package qemutest

import (
	"errors"
	"net"
	"testing"
	"time"
)

// The end of a fake closes the test's end of its socket too, and does not leave that to the garbage collector.
func TestConnectionOfAFakeThatEnded(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	fake, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fake.Write([]byte("{\"hello\":1}\n")); err != nil {
		t.Fatal(err)
	}
	f, ok := newProc(t, conn, nil)
	if !ok {
		t.Fatal("no greeting")
	}
	fake.Close()
	<-f.Gone
	if err := conn.SetDeadline(time.Time{}); !errors.Is(err, net.ErrClosed) {
		t.Errorf("the connection is open: %v", err)
	}
}
