// SPDX-License-Identifier: BSD-3-Clause

package i2c_test

import (
	"context"
	"fmt"
	"net"

	"github.com/sineferro/libhootl/qemu/devices/i2c"
)

// A sensor on a bus, and another master that reads it. In a program the one connection is of QEMU's device i2c-extern, and the
// other of its i2c-extern-controller.
func Example() {
	sensor := i2c.NewSensor()
	sensor.Set(21.5)
	bus, part := net.Pipe()
	go func() { _ = i2c.Serve(part, sensor) }()
	master := &i2c.Controller{Dial: func(context.Context) (net.Conn, error) { return bus, nil }}
	defer master.Close()

	ctx := context.Background()
	if ok, err := master.Start(ctx, 0x48, true); !ok || err != nil {
		fmt.Println("no part answers:", err)
		return
	}
	degrees, err := master.Read(ctx)
	fmt.Println(degrees, err)
	fmt.Println(master.Refuse(ctx), master.Stop(ctx)) // no more bytes
	// Output:
	// 21 <nil>
	// <nil> <nil>
}
