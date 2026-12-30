// SPDX-License-Identifier: BSD-3-Clause

package vfiouser_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"os/signal"

	"github.com/sineferro/libhootl/pcie/configspace"
	"github.com/sineferro/libhootl/pcie/vfiouser"
)

// QEMU attaches this function with -device vfio-user-pci and the path of the socket. The machine needs shared memory, as from
// -object memory-backend-memfd,share=on.
func Example() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: "card.sock"})
	if err != nil {
		fmt.Println(err)
		return
	}
	card := vfiouser.Plain(configspace.Description{
		Vendor: 0x1b36, Device: 0x0001, Class: 0x020000, BARs: []configspace.BAR{{Size: 1 << 20}}, Speed: 4, Width: 8,
	})
	fmt.Println(vfiouser.Serve(ctx, l, card, nil))
}

// doubler is a device with one register. Reading it returns twice what was written.
type doubler struct {
	vfiouser.Nothing
	*vfiouser.Function
	value uint32
}

func (d *doubler) ReadBAR(_ int, _ uint64, p []byte) {
	if len(p) == 4 {
		binary.LittleEndian.PutUint32(p, 2*d.value)
	}
}

func (d *doubler) WriteBAR(_ int, _ uint64, p []byte) {
	if len(p) == 4 {
		d.value = binary.LittleEndian.Uint32(p)
	}
}

func (d *doubler) OnReset(bool) { d.value = 0 }

func ExampleNewFunction() {
	d := &doubler{}
	d.Function = vfiouser.NewFunction(configspace.Description{Vendor: 0x1b36, BARs: []configspace.BAR{{Size: 4096}}}, d)

	// These calls stand for a machine. vfiouser.Serve(ctx, l, d.Function, nil) makes them for a real one.
	d.Attach(&vfiouser.Host{})
	b := binary.LittleEndian.AppendUint32(nil, 21)
	d.Write(0, 0, b)
	d.Read(0, 0, b)
	fmt.Println(binary.LittleEndian.Uint32(b))
	d.Reset()
	d.Read(0, 0, b)
	fmt.Println(binary.LittleEndian.Uint32(b))
	// Output:
	// 42
	// 0
}
