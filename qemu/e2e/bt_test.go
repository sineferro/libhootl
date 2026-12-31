// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/qemu/devices/inband"
	"github.com/sineferro/libhootl/qemu/qmp"
)

// The registers of the BT interface, its interrupt, and the bits of its control register.
const (
	btEnable    = lpc + 0x140
	btInterrupt = lpc + 0x144
	btStatus    = lpc + 0x148
	btControl   = lpc + 0x150
	btData      = lpc + 0x154
	btIRQ       = 143

	btClearWrite = 1 << 0
	btClearRead  = 1 << 1
	btHostAsks   = 1 << 2
	btAnswers    = 1 << 3
	btEvent      = 1 << 4
	btHostBusy   = 1 << 6
	btBusy       = 1 << 7
)

// btFirmware is a controller's end of the BT interface.
type btFirmware struct {
	m        *machine
	requests [][]byte
	waiting  [][]byte                      // the answers that the host has not read those before of
	answers  func(message []byte) [][]byte // each with its number, but without its length
}

// withBT is a controller whose firmware has the interface on.
func withBT(t *testing.T) *machine {
	m := controller(t)
	m.needsBT()
	m.write32(btInterrupt, 1|btHostBusy) // as a message comes, and as the host has read an answer
	m.write32(btEnable, 1)
	return m
}

// needsBT is needs for the host's side of the interface.
func (m *machine) needsBT() {
	m.t.Helper()
	err := m.Run(m.t.Context(), "qom-get", map[string]string{"path": "/machine/soc/lpc", "property": "bt-ctrl"})
	if errors.Is(err, qmp.ErrRefused) {
		m.lacks("host's side of BT")
	}
	if err != nil {
		m.t.Fatal(err)
	}
}

// handle takes a message, if one came, and gives the next answer once the host has read the last.
func (f *btFirmware) handle() {
	m := f.m
	came := m.read32(btStatus)
	m.write32(btStatus, came)
	if came&1 != 0 {
		m.write32(btControl, btBusy)
		m.write32(btControl, btHostAsks)
		m.write32(btControl, btClearRead)
		message := make([]byte, m.read32(btData)&0xff)
		for i := range message {
			message[i] = byte(m.read32(btData))
		}
		m.write32(btControl, btBusy)
		f.requests = append(f.requests, message)
		f.waiting = append(f.waiting, f.answers(message)...)
	}
	if len(f.waiting) == 0 || m.read32(btControl)&(btHostBusy|btAnswers) != 0 {
		return
	}
	m.write32(btControl, btClearWrite)
	for _, b := range append([]byte{byte(len(f.waiting[0]))}, f.waiting[0]...) {
		m.write32(btData, uint32(b))
	}
	f.waiting = f.waiting[1:]
	m.write32(btControl, btAnswers)
}

// numbered is the answer that respond gives, with the number of the message.
func numbered(message []byte) []byte {
	a := respond(append([]byte{message[0]}, message[2:]...))
	return append([]byte{a[0], message[1]}, a[1:]...)
}

func TestBT(t *testing.T) {
	m := withBT(t)
	f := &btFirmware{m: m}
	f.answers = func(message []byte) [][]byte {
		late := numbered(message[:3])
		late[1]--
		return [][]byte{late, numbered(message)}
	}
	m.write32(btControl, btEvent)
	m.play(btIRQ, f.handle)
	bt := &inband.BT{Monitor: m.Client}
	for name, message := range map[string][]byte{
		"the shortest message": {0x18, 1},
		"the longest answer":   append([]byte{0x18, 1}, bytes.Repeat([]byte{0xff}, 251)...),
	} {
		got, err := bt.Exchange(within(t), raw(message))
		if err != nil || !responded(got, message) {
			t.Errorf("%s is answered by %+v, %v", name, got, err)
		}
	}
	if s := m.read32(btControl); s != btEvent {
		t.Errorf("the interface is left as %#x, want only the event that the host has not looked at", s)
	}
}

func TestBTWithoutAnAnswer(t *testing.T) {
	m := controller(t)
	m.needsBT()
	fast := clock.NewScaled(clock.Real())
	if err := fast.SetScale(100); err != nil {
		t.Fatal(err)
	}
	message := raw([]byte{0x18, 1})
	message.Once = true
	if _, err := (&inband.BT{Monitor: m.Client, Clock: fast}).Exchange(within(t), message); !errors.Is(err, inband.ErrUntaken) {
		t.Errorf("a controller whose firmware does not run gives %v", err)
	}

	// The message comes, and the controller restarts before it takes it.
	m = withBT(t)
	asked := make(chan error, 1)
	go func() {
		_, err := (&inband.BT{Monitor: m.Client}).Exchange(within(t), message)
		asked <- err
	}()
	if !m.interrupt(within(t), btIRQ) {
		t.Fatal("no message came")
	}
	m.must("system_reset", nil)
	if err := <-asked; !errors.Is(err, inband.ErrRestarted) {
		t.Errorf("a controller that restarts gives %v", err)
	}
}
