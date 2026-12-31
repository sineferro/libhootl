// SPDX-License-Identifier: BSD-3-Clause

package inband_test

import (
	"context"
	"fmt"
	"net"

	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/devices/inband"
	"github.com/sineferro/libhootl/qemu/qmp"
)

var getDeviceID = ipmi.Request{NetFn: ipmi.NetFnApp, Command: 0x01}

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
	server := &inband.KCS{Monitor: monitor, Channel: 3}
	answer, err := server.Exchange(ctx, inband.Message{Request: getDeviceID})
	fmt.Printf("%+v, %v\n", answer, err)
}

// The same over SSIF. QEMU runs with the device i2c-extern-controller, and listens at bus.sock for it.
func ExampleSSIF() {
	server := &inband.SSIF{Address: 0x10, Dial: func(ctx context.Context) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", "bus.sock")
	}}
	defer server.Close()
	answer, err := server.Exchange(context.Background(), inband.Message{Request: getDeviceID})
	fmt.Printf("%+v, %v\n", answer, err)
}

// The program is the controller of a guest. QEMU runs with -chardev socket,id=bmc,path=bmc.sock,server=on,wait=off -device
// ipmi-bmc-extern,id=bmc0,chardev=bmc -device isa-ipmi-kcs,bmc=bmc0.
func ExampleServe() {
	conn, err := net.Dial("unix", "bmc.sock")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(inband.Serve(conn, func(r ipmi.Request) ipmi.Answer {
		if r.NetFn == getDeviceID.NetFn && r.Command == getDeviceID.Command {
			return ipmi.Answer{Data: make([]byte, 11)}
		}
		return ipmi.Answer{Completion: 0xc1} // an unknown command
	}))
}
