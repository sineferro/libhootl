// SPDX-License-Identifier: BSD-3-Clause

package ipmi_test

import (
	"context"
	"fmt"
	"net"

	"github.com/sineferro/libhootl/qemu/devices/ipmi"
	"github.com/sineferro/libhootl/qemu/qmp"
)

const application, getDeviceID = 0x06, 0x01

// The server asks the controller for its device ID over KCS. QEMU runs with -qmp unix:qmp.sock,server=on.
func ExampleKCS() {
	ctx := context.Background()
	conn, err := net.Dial("unix", "qmp.sock")
	if err != nil {
		fmt.Println(err)
		return
	}
	monitor, err := qmp.New(ctx, conn, qmp.Options{})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer monitor.Close()
	server := &ipmi.KCS{Monitor: monitor, Channel: 3}
	answer, err := server.Exchange(ctx, ipmi.Message{Bytes: []byte{application << 2, getDeviceID}})
	fmt.Printf("% x, %v\n", answer, err)
}

// The same over SSIF. QEMU runs with the device i2c-extern-controller, and listens at bus.sock for it.
func ExampleSSIF() {
	server := &ipmi.SSIF{Address: 0x10, Dial: func(ctx context.Context) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", "bus.sock")
	}}
	defer server.Close()
	answer, err := server.Exchange(context.Background(), ipmi.Message{Bytes: []byte{application << 2, getDeviceID}})
	fmt.Printf("% x, %v\n", answer, err)
}
