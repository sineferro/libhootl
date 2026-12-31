// SPDX-License-Identifier: BSD-3-Clause

package inband_test

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"testing/iotest"

	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/devices/inband"
	"github.com/sineferro/libhootl/qemu/devices/inband/inbandtest"
	"github.com/sineferro/libhootl/qemu/devices/inband/internal/extern"
)

func TestServe(t *testing.T) {
	near, far := net.Pipe()
	var asked []ipmi.Request
	ended := make(chan error, 1)
	go func() {
		ended <- inband.Serve(far, func(r ipmi.Request) ipmi.Answer {
			asked = append(asked, r)
			return ipmi.Answer{Completion: 0xc1, Data: r.Data} // whose bytes are the marks of frames
		})
	}()
	guest := inbandtest.NewGuest(near)
	for _, none := range [][]byte{
		{0x01, 0xa1},             // a command of QEMU's own
		{0xa0},                   // a frame of nothing
		{1, 0xaa, 0xa0},          // one that ends in an escape
		{1, 0x18, 1, 0xff, 0xa0}, // a message that does not sum to zero
		append(bytes.Repeat([]byte{7}, 400), 0xa0),
		{1, 0x18, 0xe7, 0xa0}, // a request without a command
	} {
		if _, err := near.Write(none); err != nil {
			t.Fatal(err)
		}
	}
	r := ipmi.Request{NetFn: ipmi.NetFnApp, LUN: 2, Command: 1, Data: []byte{0xa0, 0xa1, 0xaa}}
	guest.Send(t, 0xa0, r)
	if id, got := guest.Next(t); id != 0xa0 || got.Completion != 0xc1 || !bytes.Equal(got.Data, r.Data) {
		t.Errorf("the answer to 0x%02x: %+v", id, got)
	}
	guest.Send(t, 3, r)
	if id, _ := guest.Next(t); id != 3 {
		t.Errorf("the second answer is to 0x%02x", id)
	}
	near.Close()
	if err := <-ended; err != nil {
		t.Errorf("the end between two frames: %v", err)
	}
	if len(asked) != 2 || !bytes.Equal(asked[0].Bytes(), r.Bytes()) {
		t.Errorf("asked %+v", asked)
	}
}

// broken is a connection that can be read to the end of what it has, and not written to.
type broken struct {
	io.Reader
	closed bool
}

func (*broken) Write([]byte) (int, error) { return 0, errBroken }
func (b *broken) Close() error            { b.closed = true; return nil }

var errBroken = errors.New("broken")

func TestServeEnds(t *testing.T) {
	for name, c := range map[string]struct {
		stream io.Reader
		want   error
	}{
		"a read fails":    {iotest.ErrReader(errBroken), errBroken},
		"a write fails":   {bytes.NewReader([]byte{1, 0x18, 1, 0xe6, 0xa0}), errBroken},
		"within a frame":  {bytes.NewReader([]byte{1, 0x18}), io.ErrUnexpectedEOF},
		"after an escape": {bytes.NewReader([]byte{0xaa}), io.ErrUnexpectedEOF},
	} {
		conn := &broken{Reader: c.stream}
		err := inband.Serve(conn, func(ipmi.Request) ipmi.Answer { return ipmi.Answer{} })
		if !errors.Is(err, c.want) || !conn.closed {
			t.Errorf("%s: %v, closed %v", name, err, conn.closed)
		}
	}
}

// FuzzServe holds the controller to one answer for each whole request, whatever else the stream has, and to no other end than
// that of the stream.
func FuzzServe(f *testing.F) {
	f.Add([]byte{1, 0x18, 1, 0xe6, 0xa0}) // a request
	f.Add([]byte{0x01, 0xa1, 0xa0, 1, 0xaa, 0xa0})
	f.Add(append(append([]byte{1, 0x18, 1}, make([]byte, 298)...), 0xe6, 0xa0)) // the longest
	f.Fuzz(func(t *testing.T, in []byte) {
		var out bytes.Buffer
		asked := 0
		conn := struct {
			io.Reader
			io.Writer
			io.Closer
		}{bytes.NewReader(in), &out, io.NopCloser(nil)}
		err := inband.Serve(conn, func(r ipmi.Request) ipmi.Answer {
			asked++
			return ipmi.Answer{Data: r.Data[:min(len(r.Data), 297)]}
		})
		if err != nil && err != io.ErrUnexpectedEOF {
			t.Fatal(err)
		}
		answers := extern.NewReader(&out)
		for range asked {
			f, err := answers.Next()
			if err != nil || f.Command {
				t.Fatalf("the answer %+v, %v", f, err)
			}
			if m, err := extern.Parse(f.Data); err != nil || len(m.Body) < 3 || m.Body[2] != 0 {
				t.Fatalf("the answer % x, %v", m.Body, err)
			}
		}
		if f, err := answers.Next(); err != io.EOF {
			t.Fatalf("%+v, %v after the answers", f, err)
		}
	})
}
