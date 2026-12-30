// SPDX-License-Identifier: BSD-3-Clause

package espitest_test

import (
	"net"
	"path/filepath"
	"testing"

	"github.com/sineferro/libhootl/qemu/devices/espi"
	"github.com/sineferro/libhootl/qemu/devices/espi/espitest"
	"github.com/sineferro/libhootl/testing/isolate"
)

// A test has a bus in place of the emulator's.
func Example() {
	_ = func(t *testing.T) {
		path := filepath.Join(isolate.SocketDir(t), "espi.sock")
		bus := espitest.NewBus(1)
		bus.Listen(t, path)
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		host := espi.New(espi.Config{})
		go host.Serve(conn)
		host.Set(espi.Computer{Power: espi.On})
		bus.Await(t, "the computer to be on", bus.Up)
	}
}
