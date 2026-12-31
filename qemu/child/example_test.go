// SPDX-License-Identifier: BSD-3-Clause

package child_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/qemu/child"
	"github.com/sineferro/libhootl/qemu/qmp"
)

// The main of a program calls group.Reaper before anything else.
func Example() {
	run := func(ctx context.Context) error {
		var mu sync.Mutex
		qemu, err := child.Start(child.Command{
			Path: "qemu-system-x86_64",
			Args: []string{"-display", "none", "-nodefaults", "-S",
				"-drive", "if=pflash,format=raw,readonly=on,file=" + child.Quote("firmware, the newest.fd"),
				"-chardev", "socket,id=qmp,fd=3", "-object", "monitor-qmp,id=mon0,chardev=qmp",
				"-chardev", "socket,id=con,fd=4", "-serial", "chardev:con"},
			Stderr: child.Capped(&mu, os.Stderr, child.MaxStderr),
			Drain:  func(p *child.Process) { _, _ = io.Copy(os.Stdout, p.Console) },
		})
		if err != nil {
			return err
		}
		var monitor *qmp.Client
		defer func() { qemu.Finish(clock.Real(), monitor) }()
		if monitor, err = qmp.New(ctx, qemu.Monitor, qmp.Options{}); err != nil {
			return err
		}
		if err := monitor.Run(ctx, "cont", nil); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-qemu.Done():
			return errors.New("QEMU has ended")
		}
	}
	if err := run(context.Background()); err != nil {
		fmt.Println(err)
	}
}
