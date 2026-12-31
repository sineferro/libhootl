// SPDX-License-Identifier: BSD-3-Clause

package spi

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// frames is a script as the emulator sends it: s and d are the edges of the chip select, and XX is a byte of the controller's.
func frames(t testing.TB, script string) []byte {
	t.Helper()
	var out []byte
	for _, tok := range strings.Fields(script) {
		if tok == "s" || tok == "d" {
			out = append(out, tok[0], 0)
			continue
		}
		v, err := strconv.ParseUint(tok, 16, 8)
		if err != nil {
			t.Fatalf("script %q: %v", script, err)
		}
		out = append(out, 't', byte(v))
	}
	return out
}

type duplex struct {
	io.Reader
	io.Writer
	closed bool
}

func (d *duplex) Close() error { d.closed = true; return nil }

// serve has d answer in on out, and requires that the connection is closed at its end, whatever that is.
func serve(t testing.TB, in []byte, out io.Writer, d Device) error {
	t.Helper()
	conn := &duplex{Reader: bytes.NewReader(in), Writer: out}
	err := Serve(conn, d)
	if !conn.closed {
		t.Error("the connection was left open")
	}
	return err
}

// play plays raw bytes to d as one connection, and returns the answers in hexadecimal and why the connection ended.
func play(t testing.TB, d Device, in []byte) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := serve(t, in, &out, d)
	return hex.EncodeToString(out.Bytes()), err
}

// counter is a part that answers each byte of a transaction with its number, and writes down what it is told.
type counter struct {
	n   byte
	got []string
}

func (c *counter) Select() { c.n = 0; c.got = append(c.got, "select") }
func (c *counter) Exchange(in byte) byte {
	c.got = append(c.got, fmt.Sprintf("%02x", in))
	c.n++
	return c.n
}
func (c *counter) Deselect() { c.got = append(c.got, "deselect") }

func TestServe(t *testing.T) {
	for _, c := range []struct {
		name     string
		sent     []byte
		answered string
		told     string
		ends     error
	}{
		{"each byte is answered once, and the edges are not", frames(t, "s 10 20 d s d s 30 d"),
			"010201", "select 10 20 deselect select deselect select 30 deselect", nil},
		{"a connection may end within a transaction", frames(t, "s 10"), "01", "select 10", nil},
		{"half a request is a connection cut off", append(frames(t, "s 10"), 't'), "01", "select 10", io.ErrUnexpectedEOF},
		{"a request of no known kind", append([]byte{'x', 0}, frames(t, "s 10")...), "", "", ErrFrame},
		{"a byte to a part that is not selected", frames(t, "10"), "", "", ErrFrame},
		{"a byte after the end", frames(t, "s d 10"), "", "select deselect", ErrFrame},
		{"an end without a beginning", frames(t, "d"), "", "", ErrFrame},
		{"two beginnings", frames(t, "s 10 s 20"), "01", "select 10", ErrFrame},
		{"a beginning with a value", []byte{'s', 1}, "", "", ErrFrame},
		{"an end with a value", append(frames(t, "s"), 'd', 1), "", "select", ErrFrame},
	} {
		t.Run(c.name, func(t *testing.T) {
			part := &counter{}
			answered, ends := play(t, part, c.sent)
			if answered != c.answered || !errors.Is(ends, c.ends) {
				t.Errorf("answered %q and ended with %v, want %q and %v", answered, ends, c.answered, c.ends)
			}
			if told := strings.Join(part.got, " "); told != c.told {
				t.Errorf("the part was told %q, want %q", told, c.told)
			}
		})
	}
	t.Run("an answer that cannot be sent ends the connection", func(t *testing.T) {
		if err := serve(t, frames(t, "s 10 20"), failing{}, &counter{}); !errors.Is(err, errBroken) {
			t.Errorf("ended with %v", err)
		}
	})
}

var errBroken = errors.New("broken")

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errBroken }

// emulator is QEMU's end of a connection, which waits for each answer before it goes on.
type emulator struct {
	t    *testing.T
	conn net.Conn
}

func (e emulator) says(step, value byte) {
	e.t.Helper()
	if _, err := e.conn.Write([]byte{step, value}); err != nil {
		e.t.Fatal(err)
	}
}

func (e emulator) exchange(sent ...byte) (got []byte) {
	e.t.Helper()
	for _, b := range sent {
		e.says('t', b)
		var answer [1]byte
		if _, err := io.ReadFull(e.conn, answer[:]); err != nil {
			e.t.Fatal(err)
		}
		got = append(got, answer[0])
	}
	return got
}

// A machine that is reset ends the transaction. One whose connection is lost within a transaction begins a new one on the next.
func TestTransactionCutShort(t *testing.T) {
	part := registers(t, plain, nil)
	connect := func() (e emulator, leave func()) {
		conn, far := net.Pipe()
		served := make(chan error, 1)
		go func() { served <- Serve(far, part) }()
		return emulator{t, conn}, func() {
			t.Helper()
			conn.Close()
			if err := <-served; err != nil {
				t.Errorf("Serve = %v", err)
			}
		}
	}
	read := func(e emulator) {
		t.Helper()
		e.says('s', 0)
		if got := e.exchange(0x52, 0x10, 0); !slices.Equal(got, []byte{0xee, 0xee, 0xa0}) {
			t.Errorf("a whole read is answered by % x", got)
		}
		e.says('d', 0)
	}
	e, leave := connect()
	e.says('s', 0)
	e.exchange(0x57) // the reset comes here
	e.says('d', 0)
	read(e)
	e.says('s', 0)
	e.exchange(0x57)
	leave()
	e, leave = connect()
	read(e)
	leave()
}

func FuzzServe(f *testing.F) {
	for _, p := range parts() {
		for _, s := range p.steps {
			f.Add(frames(f, s.script))
		}
	}
	for _, raw := range []string{"x\x00", "s", "s\x01", "s\x00s\x00", "s\x00d\x00d\x00", "s\x00d\x01", "t\x00"} {
		f.Add([]byte(raw))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		want, legal, selected, i := 0, true, false, 0
		for ; legal && i+1 < len(in); i += 2 {
			switch {
			case in[i] == 't' && selected:
				want++
			case in[i] == 's' && !selected && in[i+1] == 0, in[i] == 'd' && selected && in[i+1] == 0:
				selected = !selected
			default:
				legal = false
			}
		}
		for _, p := range parts() {
			out, err := play(t, registers(t, p.layout, nil), in)
			if len(out) != 2*want {
				t.Fatalf("%s: %d answers to %d bytes", p.name, len(out)/2, want)
			}
			if (err == nil) != (legal && len(in)%2 == 0) || !legal && !errors.Is(err, ErrFrame) {
				t.Fatalf("%s: a connection of legal requests alone: %v, and it ended with %v", p.name, legal, err)
			}
			// The part cannot know a byte as it answers it.
			if n := len(in); legal && n >= 2 && n%2 == 0 && in[n-2] == 't' {
				other := bytes.Clone(in)
				other[n-1] ^= 0xff
				if got, _ := play(t, registers(t, p.layout, nil), other); got != out {
					t.Fatalf("%s: another last byte is answered by %s and not %s", p.name, got, out)
				}
			}
		}
	})
}
