// SPDX-License-Identifier: BSD-3-Clause

package rmcptest_test

import (
	"bytes"
	"testing"

	"github.com/sineferro/libhootl/net/rmcp"
)

// Outgoing sees the packets of serial over LAN too, and what it returns is sent in their place.
func TestSOLOutgoing(t *testing.T) {
	c, s, p, _, ctx := loggedIn(t)
	sol, err := s.Activate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.took(1)
	var made []byte
	c.Outgoing = func(b []byte) [][]byte { made = b; return [][]byte{b, b} }
	if err := sol.Send(ctx, rmcp.SOL{Sequence: 1, Data: []byte("a")}); err != nil {
		t.Fatal(err)
	}
	if all := p.took(2); packetOf(t, made).Type != rmcp.PayloadSOL || !bytes.Equal(all[0], made) || !bytes.Equal(all[1], made) {
		t.Errorf("sent %x, want %x twice", all, made)
	}
}
