// SPDX-License-Identifier: BSD-3-Clause

package inbandtest_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/devices/inband/inbandtest"
	"github.com/sineferro/libhootl/qemu/devices/inband/internal/extern"
)

// failing is a test that Fatal ends by a panic with itself.
type failing struct{ testing.TB }

func (failing) Helper()                 {}
func (f failing) Fatal(...any)          { panic(f) }
func (f failing) Fatalf(string, ...any) { panic(f) }

// A program that answers something else than it was asked fails its test.
func TestAnswerToAnother(t *testing.T) {
	asked := ipmi.Request{NetFn: 6, LUN: 1, Command: 2}
	for _, c := range []struct {
		name string
		id   byte
		body []byte
		fine bool
	}{
		{"its own", 3, []byte{0x1d, 2, 0xc1, 9}, true},
		{"one under another id", 4, []byte{0x1d, 2, 0}, false},
		{"one to another function", 3, []byte{0x21, 2, 0}, false},
		{"one to another command", 3, []byte{0x1d, 1, 0}, false},
		{"one from another LUN", 3, []byte{0x1c, 2, 0}, false},
		{"one without a completion code", 3, []byte{0x1d, 2}, false},
	} {
		answer := bytes.NewReader(extern.Append(nil, extern.Message{ID: c.id, Body: c.body}.Frame()))
		guest := inbandtest.NewGuest(struct {
			io.Reader
			io.Writer
		}{answer, io.Discard})
		guest.Send(t, 3, asked)
		func() {
			defer func() {
				if failed := recover() != nil; failed == c.fine {
					t.Errorf("%s: failed %v", c.name, failed)
				}
			}()
			if id, got := guest.Next(failing{t}); id != 3 || got.Completion != 0xc1 || !bytes.Equal(got.Data, []byte{9}) {
				t.Errorf("%s: %+v under %d", c.name, got, id)
			}
		}()
	}
}
