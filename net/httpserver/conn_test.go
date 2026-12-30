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

// If the connection were closed first, a waiting client could have its place before it is counted as free. The count would be too
// high for a moment, and the log could say that the server is full although it is not.
func TestPlaceIsCountedFreeBeforeItIs(t *testing.T) {
	counted := false
	c := &conn{leave: func() { counted = true }, Conn: closes{f: func() {
		if !counted {
			t.Error("the connection closes before its place is counted as free")
		}
	}}}
	c.Close()
	if !counted {
		t.Error("the place is not counted as free")
	}
}
