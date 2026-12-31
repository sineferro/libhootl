// SPDX-License-Identifier: BSD-3-Clause

package inband

import (
	"bytes"
	"errors"
	"testing"

	"github.com/sineferro/libhootl/ipmi"
)

func message(n int) []byte {
	m := make([]byte, n)
	for i := range m {
		m[i] = byte(i + 1)
	}
	return m
}

// join is the message that parts send, as a controller's driver takes them up.
func join(t testing.TB, parts []part) []byte {
	t.Helper()
	var out []byte
	for i, p := range parts {
		want := writeMid
		switch {
		case len(parts) == 1:
			want = writeOnly
		case i == 0:
			want = writeFirst
		case i == len(parts)-1:
			want = writeLast
		}
		short := p.cmd != writeLast && p.cmd != writeOnly && len(p.data) != maxBlock
		if p.cmd != want || len(p.data) == 0 || len(p.data) > maxBlock || short {
			t.Fatalf("part %d: command %d with %d bytes of %d parts", i, p.cmd, len(p.data), len(parts))
		}
		out = append(out, p.data...)
	}
	return out
}

func TestCut(t *testing.T) {
	for _, c := range []struct{ n, parts int }{{2, 1}, {31, 1}, {32, 1}, {33, 2}, {64, 2}, {65, 3}, {96, 3}, {255, 8}} {
		msg := message(c.n)
		parts, err := cut(msg)
		if err != nil || len(parts) != c.parts {
			t.Fatalf("%d bytes: %d parts, %v; want %d", c.n, len(parts), err, c.parts)
		}
		if got := join(t, parts); !bytes.Equal(got, msg) {
			t.Errorf("%d bytes sent as %x", c.n, got)
		}
	}
	if _, err := cut(message(256)); !errors.Is(err, ErrLength) {
		t.Errorf("256 bytes: %v", err)
	}
}

// blocks cuts msg into the blocks a controller answers with.
func blocks(msg []byte) [][]byte {
	if len(msg) < maxBlock || len(msg) == maxBlock && msg[0] != 0 {
		return [][]byte{msg}
	}
	out := [][]byte{append([]byte{0, 1}, msg[:30]...)}
	msg = msg[30:]
	for n := byte(0); ; n++ {
		if len(msg) < maxBlock {
			return append(out, append([]byte{lastBlock}, msg...))
		}
		out = append(out, append([]byte{n}, msg[:31]...))
		msg = msg[31:]
	}
}

func TestAnswer(t *testing.T) {
	for _, n := range []int{3, 31, 32, 33, 61, 62, 63, 64, 93, 255} {
		msg := message(n)
		bs := blocks(msg)
		var a incoming
		done, err := a.start(bs[0])
		for _, b := range bs[1:] {
			if done || err != nil {
				t.Fatalf("%d bytes: ended early: %v", n, err)
			}
			done, err = a.add(b)
		}
		if !done || err != nil || !bytes.Equal(a.msg, msg) {
			t.Errorf("%d bytes: done %t, %v, %x", n, done, err, a.msg)
		}
	}
}

func TestAnswerRefusals(t *testing.T) {
	full := bytes.Repeat([]byte{5}, maxBlock)
	multi := append([]byte{0, 1}, full[2:]...)
	for _, c := range []struct {
		name   string
		start  []byte
		next   [][]byte
		want   error
		atNext bool
	}{
		{"empty", nil, nil, errEmpty, false},
		{"too short", []byte{4, 1}, nil, errBlock, false},
		{"over a block", bytes.Repeat([]byte{5}, maxBlock+1), nil, errBlock, false},
		{"a second block of a single answer", []byte{4, 1, 0}, [][]byte{{lastBlock, 1}}, errBlock, true},
		{"a block out of order", multi, [][]byte{append([]byte{1}, full[1:]...)}, errBlock, true},
		{"a short middle block", multi, [][]byte{append([]byte{0}, full[2:]...)}, errBlock, true},
		{"an empty block", multi, [][]byte{nil}, errBlock, true},
		{"after the last", multi, [][]byte{{lastBlock, 1, 2, 3}, {lastBlock, 1}}, errBlock, true},
		{"over the bound", multi, [][]byte{
			append([]byte{0}, full[1:]...), append([]byte{1}, full[1:]...), append([]byte{2}, full[1:]...),
			append([]byte{3}, full[1:]...), append([]byte{4}, full[1:]...), append([]byte{5}, full[1:]...),
			append([]byte{6}, full[1:]...), append([]byte{7}, full[1:]...), append([]byte{8}, full[1:]...)}, errLong, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var a incoming
			_, err := a.start(c.start)
			if !c.atNext && !errors.Is(err, c.want) {
				t.Fatalf("start: %v, want %v", err, c.want)
			}
			if c.atNext && err != nil {
				t.Fatalf("start: %v", err)
			}
			for _, b := range c.next {
				if _, err = a.add(b); err != nil {
					break
				}
			}
			if c.atNext && !errors.Is(err, c.want) {
				t.Errorf("error %v, want %v", err, c.want)
			}
		})
	}
}

func FuzzAnswer(f *testing.F) {
	for _, n := range []int{3, 32, 33, 62, 255} {
		var seed []byte
		for _, b := range blocks(message(n)) {
			seed = append(append(seed, byte(len(b))), b...)
		}
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		var a incoming
		first := true
		for len(in) > 0 {
			n := min(int(in[0]), len(in)-1)
			block := in[1 : 1+n]
			in = in[1+n:]
			var done bool
			var err error
			if first {
				done, err = a.start(block)
			} else {
				done, err = a.add(block)
			}
			first = false
			if err != nil {
				for _, want := range []error{errEmpty, errBlock, errLong} {
					if errors.Is(err, want) {
						err = nil
					}
				}
				if err != nil {
					t.Fatalf("error %v", err)
				}
				return
			}
			if len(a.msg) > maxSSIF {
				t.Fatalf("a message of %d bytes", len(a.msg))
			}
			if done {
				if len(a.msg) < 3 {
					t.Fatalf("a whole answer of %d bytes", len(a.msg))
				}
				return
			}
		}
	})
}

func FuzzCut(f *testing.F) {
	for _, n := range []int{0, 30, 31, 62, 253} {
		f.Add(message(n))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		msg := ipmi.Request{NetFn: 6, Command: 1, Data: data}.Bytes()
		parts, err := cut(msg)
		if err != nil {
			if !errors.Is(err, ErrLength) {
				t.Fatalf("error %v", err)
			}
			return
		}
		if got := join(t, parts); !bytes.Equal(got, msg) {
			t.Fatalf("%x sent as %x", msg, got)
		}
	})
}
