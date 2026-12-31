// SPDX-License-Identifier: BSD-3-Clause

// Package inbandtest replaces QEMU in tests of programs that use Serve of package inband. A Guest is a virtual machine whose
// controller is such a program.
package inbandtest

import (
	"io"
	"testing"

	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/devices/inband/internal/extern"
)

// Guest is a guest that asks the controller at the other end of a connection.
type Guest struct {
	conn   io.ReadWriter
	frames *extern.Reader
	asked  map[byte]ipmi.Request // by the ids that they were last sent under
}

// NewGuest makes a guest whose QEMU has conn to its controller.
func NewGuest(conn io.ReadWriter) *Guest {
	return &Guest{conn, extern.NewReader(conn), map[byte]ipmi.Request{}}
}

// Send sends a request under an id of QEMU's.
func (g *Guest) Send(t testing.TB, id byte, r ipmi.Request) {
	t.Helper()
	g.asked[id] = r
	if _, err := g.conn.Write(extern.Append(nil, extern.Message{ID: id, Body: r.Bytes()}.Frame())); err != nil {
		t.Fatal(err)
	}
}

// Next waits for the next answer, and returns it with the id of its request. It fails the test if the answer is not to the
// request that was last sent under that id, or comes from another LUN. How long it waits is up to the connection.
func (g *Guest) Next(t testing.TB) (id byte, answer ipmi.Answer) {
	t.Helper()
	f, err := g.frames.Next()
	if err != nil || f.Command {
		t.Fatalf("the answer: %+v, %v", f, err)
	}
	m, err := extern.Parse(f.Data)
	if err != nil {
		t.Fatal(err)
	}
	r, sent := g.asked[m.ID]
	answer, err = r.ParseAnswer(m.Body)
	if !sent || err != nil || m.Body[0]&3 != r.LUN&3 {
		t.Fatalf("the answer % x under the id 0x%02x is not to the request %+v", m.Body, m.ID, r)
	}
	return m.ID, answer
}
