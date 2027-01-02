// SPDX-License-Identifier: BSD-3-Clause

package snmp

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// failsafe ends what hangs. No test that passes waits for it.
const failsafe = time.Minute

func listen(t *testing.T) net.PacketConn {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestServe(t *testing.T) {
	c := listen(t)
	a := agent(t, threeRows().view, 0)
	get, err := encode("public", pdu{kind: pduGet, requestID: 5, bindings: asks(OID{1, 3, 1})})
	if err != nil {
		t.Fatal(err)
	}
	// Asked before the serving starts, as the table is no View for two at once.
	want := a.Answer(get)
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan error, 1)
	go func() { over <- a.Serve(ctx, c) }()

	client, err := net.Dial("udp", c.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(failsafe)); err != nil {
		t.Fatal(err)
	}
	long, err := encode("public", pdu{kind: pduGet, requestID: 6,
		bindings: []Binding{set(OID{1, 3}, Text(strings.Repeat("a", 9000)))}})
	if err != nil {
		t.Fatal(err)
	}
	// What gets no answer does not end the serving.
	for _, b := range [][]byte{[]byte("nonsense"), long, get} {
		if _, err := client.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	answer := make([]byte, 2048)
	n, err := client.Read(answer)
	if err != nil || !bytes.Equal(answer[:n], want) {
		t.Errorf("answer %x, %v", answer[:n], err)
	}

	cancel()
	if err := <-over; err != nil {
		t.Errorf("Serve ends with %v", err)
	}
	if err := c.Close(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("the socket was left open: %v", err)
	}
}

// A socket that fails ends the serving with its error, and is closed too.
func TestServeOfASocketThatFails(t *testing.T) {
	c := listen(t)
	if err := c.SetReadDeadline(time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if err := agent(t, threeRows().view, 0).Serve(context.Background(), c); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("Serve ends with %v", err)
	}
	if err := c.Close(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("the socket was left open: %v", err)
	}
}
