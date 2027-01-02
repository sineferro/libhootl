// SPDX-License-Identifier: BSD-3-Clause

package child

import "sync"

// Tail keeps the newest bytes that are written to it, such as the end of what a console has said. It is safe for concurrent
// use.
type Tail struct {
	mu   sync.Mutex
	most int
	buf  []byte
	next int // where the next byte goes, once the buffer is full
}

// NewTail returns a Tail that keeps at most most bytes. Its memory grows with what is written, up to that.
func NewTail(most int) *Tail { return &Tail{most: most} }

// Write takes all of b. It never fails.
func (t *Tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(b)
	if len(t.buf) < t.most {
		room := min(len(b), t.most-len(t.buf))
		t.buf = append(t.buf, b[:room]...)
		b = b[room:]
	}
	if len(b) >= t.most {
		copy(t.buf, b[len(b)-t.most:])
		t.next = 0
		return n, nil
	}
	for len(b) > 0 {
		c := copy(t.buf[t.next:], b)
		t.next = (t.next + c) % t.most
		b = b[c:]
	}
	return n, nil
}

// Text returns a copy of what is kept, oldest first.
func (t *Tail) Text() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]byte, 0, len(t.buf))
	out = append(out, t.buf[t.next:]...)
	return append(out, t.buf[:t.next]...)
}
