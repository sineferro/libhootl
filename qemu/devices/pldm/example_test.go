// SPDX-License-Identifier: BSD-3-Clause

package pldm_test

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"

	"github.com/sineferro/libhootl/qemu/devices/i2c"
	"github.com/sineferro/libhootl/qemu/devices/pldm"
)

// card is a part that runs a new version as soon as it has it.
type card struct {
	mu      sync.Mutex
	version string
}

func (c *card) State() pldm.State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return pldm.State{Active: c.version}
}

func (c *card) Allowed(version string) bool { return version != "" }

func (c *card) Flash(version string, wanted func() bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !wanted() {
		return false
	}
	c.version = version
	return true
}

// A device that is asked for its endpoint ID. In a program the two connections are of QEMU's devices i2c-extern and
// i2c-extern-controller, and the firmware of the emulated controller asks.
func Example() {
	device := pldm.New(pldm.Config{Address: 0x1d, Controller: 0x10, IANA: 32473, Component: 1,
		Log: slog.Default()})
	device.Bind(&card{version: "1.0"})

	bus, target := net.Pipe()
	go func() { _ = i2c.Serve(target, device) }()
	back, master := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go device.Run(ctx, func(context.Context) (net.Conn, error) { return master, nil })

	controller := &i2c.Controller{Dial: func(context.Context) (net.Conn, error) { return bus, nil }}
	defer controller.Close()
	getEndpointID := []byte{0x0f, 0x08, 0x21, 0x01, 0x00, 0x08, 0xc8, 0x00, 0x81, 0x02, 0x43}
	taken, err := controller.Send(ctx, 0x1d, getEndpointID)
	fmt.Println(taken, err)

	answer := &inbox{stopped: make(chan struct{})}
	go func() { _ = i2c.Serve(back, answer) }()
	<-answer.stopped
	fmt.Printf("% x\n", answer.got)
	// Output:
	// 11 <nil>
	// 0f 0c 3b 01 08 00 c0 00 01 02 00 00 00 00 2b
}

// inbox takes one message, as the controller does.
type inbox struct {
	got     []byte
	stopped chan struct{}
}

func (*inbox) Start(toRead bool) bool { return !toRead }
func (b *inbox) Write(v byte) bool    { b.got = append(b.got, v); return true }
func (*inbox) Read() byte             { return 0xff }
func (b *inbox) Stop()                { close(b.stopped) }
