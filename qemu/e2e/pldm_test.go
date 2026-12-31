// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"bytes"
	"context"
	"net"
	"testing"

	"github.com/sineferro/libhootl/qemu/devices/i2c"
	"github.com/sineferro/libhootl/qemu/devices/pldm"
)

// inbox is a controller's firmware that takes what others write to it.
type inbox struct {
	bus
	wrote []byte
	got   chan []byte
}

func (f *inbox) handle() {
	status := f.m.read32(f.at + busStatus)
	f.m.write32(f.at+busStatus, status&^received)
	switch b := byte(f.m.read32(f.at+busByte) >> 8); {
	case status&stopped != 0:
		f.got <- f.wrote
		f.wrote = nil
	case status&(matched|received) == received:
		f.wrote = append(f.wrote, b)
	}
	if status&received != 0 {
		f.m.write32(f.at+busStatus, received) // the device goes on from here
	}
}

// A device is asked for its endpoint ID by a write, and answers by a write of its own on the same bus.
func TestPLDMDevice(t *testing.T) {
	const address = 0x1d
	target, master := socket(t), socket(t)
	m := controller(t, "-chardev", listening("device", target),
		"-device", "i2c-extern,chardev=device,bus=aspeed.i2c.bus.8,address=0x1d",
		"-chardev", listening("answers", master), "-device", "i2c-extern-controller,chardev=answers,bus=aspeed.i2c.bus.8")
	b := m.bus(targetBus)
	m.write32(b.at+busAddress, targetAddress)
	m.write32(b.at+busEnable, 1|2)
	m.write32(b.at+busInterrupt, taken|notTaken)

	device := pldm.New(pldm.Config{Address: address, Controller: targetAddress})
	conn, listens := m.dial(target), make(chan struct{})
	served := make(chan error, 1)
	go func() { served <- i2c.Serve(conn, device) }()
	ctx, cancel := context.WithCancel(within(t))
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		device.Run(ctx, func(ctx context.Context) (net.Conn, error) {
			<-listens
			return new(net.Dialer).DialContext(ctx, "unix", master)
		})
	}()
	t.Cleanup(func() { cancel(); <-ran; conn.Close(); <-served })

	ask := []byte{0x0f, 0x08, 0x21, 0x01, 0x00, 0x08, 0xc8, 0x00, 0x81, 0x02, 0x43}
	if _, took := b.transfer(address, ask, 0); took != len(ask)+1 {
		t.Errorf("the device took %d bytes", took)
	}
	f := &inbox{bus: b, got: make(chan []byte, 1)}
	m.write32(b.at+busStatus, 0xffffffff)
	m.write32(b.at+busInterrupt, 0x7fff)
	m.play(targetIRQ, f.handle)
	close(listens)
	want := []byte{0x0f, 0x0c, 0x3b, 0x01, 0x08, 0x00, 0xc0, 0x00, 0x01, 0x02, 0x00, 0x00, 0x00, 0x00, 0x2b}
	select {
	case got := <-f.got:
		if !bytes.Equal(got, want) {
			t.Errorf("it answers % x, want % x", got, want)
		}
	case <-ctx.Done():
		t.Error("it does not answer")
	}
}
