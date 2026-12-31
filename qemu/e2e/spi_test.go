// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/sineferro/libhootl/qemu/devices/spi"
	"github.com/sineferro/libhootl/qemu/qmp"
)

// chipSelect is the first chip select of the AST2600's SPI1 controller, worked a byte at a time.
type chipSelect struct{ *machine }

// The registers of the controller, and the modes of a chip select: the firmware moves each byte itself, and the part is
// selected or not.
const (
	spiConfig   = 0x1e630000
	spiControl  = 0x1e630010
	spiWindow   = 0x30000000 // where the bytes go
	spiWritable = 1 << 16    // so that writes to the window reach the part

	userSelected   = 3
	userDeselected = 3 | 1<<2
)

// begin selects the part and sends it bytes.
func (c chipSelect) begin(sent ...byte) {
	c.write32(spiConfig, c.read32(spiConfig)|spiWritable)
	c.write32(spiControl, userSelected)
	for _, b := range sent {
		c.qtest("writeb %#x %#x", spiWindow, b)
	}
}

// transaction sends bytes to the part, and then reads n.
func (c chipSelect) transaction(sent []byte, n int) (read []byte) {
	c.begin(sent...)
	for range n {
		read = append(read, byte(c.number(c.qtest("readb %#x", spiWindow))))
	}
	c.write32(spiControl, userDeselected)
	return read
}

// needs skips the test if the QEMU does not have a device, or fails it if LIBHOOTL_E2E is "required".
func (m *machine) needs(device string) {
	m.t.Helper()
	err := m.Run(m.t.Context(), "device-list-properties", map[string]string{"typename": device})
	if errors.Is(err, qmp.ErrRefused) {
		m.lacks("device " + device)
	} else if err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) lacks(what string) {
	m.t.Helper()
	if os.Getenv("LIBHOOTL_E2E") == "required" {
		m.t.Fatalf("this QEMU has no %s", what)
	}
	m.t.Skipf("this QEMU has no %s", what)
}

func TestPartOnAnSPIBus(t *testing.T) {
	controller(t).needs("ssi-extern")
	type write struct {
		address uint32
		value   byte
	}
	writes := make(chan write, 1)
	part, err := spi.NewRegisters(spi.Layout{Read: 0x52, Write: 0x57, Address: 2, Dummy: 1, Idle: 0xee},
		map[uint32]spi.Register{0x100: {Value: 0x2a}, 0x101: {Value: 0xf0, Writable: 0x0f}, 0x102: {}},
		func(address uint32, value byte) { writes <- write{address, value} })
	if err != nil {
		t.Fatal(err)
	}
	path, resets := socket(t), make(chan struct{}, 1)
	m := start(t, arm, qmp.Options{Handler: func(e qmp.Event) {
		if e.Name == "RESET" {
			resets <- struct{}{}
		}
	}}, "-machine", "ast2600-evb", "-chardev", listening("part", path),
		"-device", "ssi-extern,chardev=part,bus=ssi.1,cs=0,idle-value=0x99")
	c := chipSelect{m}
	reads := func(when string, want ...byte) {
		t.Helper()
		if got := c.transaction([]byte{0x52, 1, 0, 0}, len(want)); !bytes.Equal(got, want) {
			t.Errorf("%s the firmware reads % x, want % x", when, got, want)
		}
	}
	for _, value := range []byte{1, 2} { // on the second connection as on the first
		reads("without the part", 0x99, 0x99)
		conn := m.dial(path)
		served := make(chan error, 1)
		go func() { served <- spi.Serve(conn, part) }()
		if !part.Set(0x102, value) {
			t.Fatal("the part has no such register")
		}
		reads("at first", 0x2a, 0xf0|value-1, value, 0xee)
		c.transaction([]byte{0x57, 1, 1, value}, 0)
		select {
		case got := <-writes:
			if want := (write{0x101, 0xf0 | value}); got != want {
				t.Errorf("the program is told of %+v, want %+v", got, want)
			}
		default:
			t.Error("the program is not told of a write")
		}
		c.begin(0x57, 1)
		m.must("system_reset", nil)
		select {
		case <-resets:
		case <-within(t).Done():
			t.Fatal("the machine was not reset")
		}
		reads("after a reset within a transaction", 0x2a, 0xf0|value)
		conn.Close()
		if err := <-served; errors.Is(err, spi.ErrFrame) {
			t.Errorf("the part ended with %v", err)
		}
	}
}
