// SPDX-License-Identifier: BSD-3-Clause

package espi_test

import (
	"context"
	"fmt"
	"net"

	"github.com/sineferro/libhootl/qemu/devices/espi"
)

// A QEMU has the device espi-extern with a socket at which it listens. Its controller sees the computer go on.
func Example() {
	conn, err := net.Dial("unix", "espi.sock")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer conn.Close()
	host := espi.New(espi.Config{Temperature: func() (int, bool) { return 45, true }})
	go host.Serve(conn)
	host.Set(espi.Computer{Power: espi.On})
	fmt.Println("the wires show it:", host.Settle(context.Background()))
}
