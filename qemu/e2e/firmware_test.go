// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/devices/inband"
	"github.com/sineferro/libhootl/qemu/qmp"
)

// controller is an AST2600 whose firmware a test plays.
func controller(t testing.TB, args ...string) *machine {
	t.Helper()
	m := start(t, arm, qmp.Options{}, append([]string{"-machine", "ast2600-evb"}, args...)...)
	m.qtest("irq_intercept_in /machine/soc/a7mpcore")
	return m
}

// play runs what the firmware does at each interrupt n, until the test ends.
func (m *machine) play(n int, handle func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for m.interrupt(ctx, n) && ctx.Err() == nil && !m.t.Failed() {
			handle()
		}
	}()
	m.t.Cleanup(func() { cancel(); <-done })
}

// respond answers an IPMI message by its netfn and command: with its data.
func respond(message []byte) []byte {
	return append([]byte{message[0] | 1<<2, message[1], 0}, message[2:]...)
}

// raw is the message of these bytes, which are two or more.
func raw(b []byte) inband.Message {
	r, _ := ipmi.ParseRequest(b)
	return inband.Message{Request: r}
}

// responded says whether got is the answer that respond gives.
func responded(got ipmi.Answer, message []byte) bool {
	return got.Completion == 0 && bytes.Equal(got.Data, message[2:])
}

// The registers of KCS channel 3, and its interrupt.
const (
	lpc          = 0x1e789000
	lpcEnable    = lpc + 0x00
	lpcInterrupt = lpc + 0x08
	lpcKCS       = lpc + 0x10
	idr3         = lpc + 0x2c
	odr3         = lpc + 0x38
	str3         = lpc + 0x44
	lpcIRQ       = 140
)

// The states of the interface, which are the upper two bits of its status.
const (
	idleState uint32 = iota << 6
	readState
	writeState
	errorState
)

// kcsFirmware is a controller's end of the KCS interface, as the flow charts of IPMI have it.
type kcsFirmware struct {
	m      *machine
	astray int // the byte written, counted from 1, that it takes into its error state

	written        int
	phase          int
	message, reply []byte
}

const (
	receiving = iota
	last      // the next byte is the message's last
	answering
	aborting
	aborted
)

func (f *kcsFirmware) state(s uint32) {
	f.m.write32(str3, f.m.read32(str3)&0x3f|s)
}

// handle takes the byte that the host wrote. The state goes before the byte is read, as the host looks at it from then on.
func (f *kcsFirmware) handle() {
	command := f.m.read32(str3)&8 != 0
	take := func(s uint32) byte {
		f.state(s)
		return byte(f.m.read32(idr3))
	}
	say := func(b byte) { f.m.write32(odr3, uint32(b)) }
	if f.written++; f.written == f.astray {
		take(errorState)
		return
	}
	if command {
		say(0)
		switch code := take(writeState); code {
		case 0x61:
			f.phase, f.message = receiving, nil
		case 0x62:
			f.phase = last
		case 0x60:
			f.phase = aborting
		default:
			f.m.t.Errorf("the host writes the code %#x", code)
		}
		return
	}
	switch f.phase {
	case receiving:
		say(0)
		f.message = append(f.message, take(writeState))
	case last:
		f.message = append(f.message, take(readState))
		f.phase, f.reply = answering, respond(f.message)
		say(f.reply[0])
		f.reply = f.reply[1:]
	case aborting:
		take(readState)
		say(1)
		f.phase = aborted
	case aborted:
		take(idleState)
		say(0)
	case answering:
		if len(f.reply) == 0 {
			take(idleState)
			say(0)
			return
		}
		if b := take(readState); b != 0x68 {
			f.m.t.Errorf("the host asks for a byte by %#x", b)
		}
		say(f.reply[0])
		f.reply = f.reply[1:]
	}
}

func (m *machine) enableKCS() {
	m.write32(lpcEnable, 1<<7)
	m.write32(lpcKCS, 1<<2)
	m.write32(lpcInterrupt, 1<<3)
}

func TestKCS(t *testing.T) {
	m := controller(t)
	m.enableKCS()
	f := &kcsFirmware{m: m}
	m.play(lpcIRQ, f.handle)
	for _, c := range []struct {
		name    string
		message []byte
		astray  int // of the bytes of this message
	}{
		{"the shortest message", []byte{0x18, 1}, 0},
		{"one that is long", append([]byte{0x18, 1}, bytes.Repeat([]byte{0x61, 0x60, 0xff, 0}, 16)...), 0},
		{"one that goes astray, is aborted and sent again", []byte{0x18, 1, 2, 3}, 3},
	} {
		if c.astray != 0 {
			f.astray = f.written + c.astray
		}
		got, err := (&inband.KCS{Monitor: m.Client, Channel: 3}).Exchange(within(t), raw(c.message))
		if err != nil || !responded(got, c.message) {
			t.Errorf("%s is answered by %+v, %v", c.name, got, err)
		}
	}
}

func TestKCSWithoutAnAnswer(t *testing.T) {
	m := controller(t)
	ask := func(k inband.KCS, once bool) error {
		k.Monitor = m.Client
		_, err := k.Exchange(within(t), inband.Message{Request: ipmi.Request{NetFn: 6, Command: 1}, Once: once})
		return err
	}
	if err := ask(inband.KCS{Channel: 9}, false); !errors.Is(err, inband.ErrNoChannel) {
		t.Errorf("a channel that is not there gives %v", err)
	}
	fast := clock.NewScaled(clock.Real())
	if err := fast.SetScale(100); err != nil {
		t.Fatal(err)
	}
	if err := ask(inband.KCS{Channel: 3, Clock: fast}, true); !errors.Is(err, inband.ErrUntaken) {
		t.Errorf("a controller whose firmware does not run gives %v", err)
	}

	// The firmware takes a byte and then restarts.
	m = controller(t)
	m.enableKCS()
	asked := make(chan error, 1)
	go func() { asked <- ask(inband.KCS{Channel: 3}, false) }()
	if !m.interrupt(within(t), lpcIRQ) {
		t.Fatal("no byte came")
	}
	m.must("system_reset", nil)
	if err := <-asked; !errors.Is(err, inband.ErrRestarted) {
		t.Errorf("a controller that restarts gives %v", err)
	}
}
