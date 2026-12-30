// SPDX-License-Identifier: BSD-3-Clause

package qmp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"

	"github.com/sineferro/libhootl/qemu/qmp"
)

// A QEMU with -qmp unix:qmp.sock,server=on,wait=off -S is asked how it is, and set running.
func Example() {
	conn, err := net.Dial("unix", "qmp.sock")
	if err != nil {
		fmt.Println(err)
		return
	}
	c, err := qmp.New(context.Background(), conn, qmp.Options{Handler: func(e qmp.Event) { fmt.Println("event", e.Name) }})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer c.Close()
	answer, err := c.Query(context.Background(), "query-status", nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	var status struct{ Status string }
	fmt.Println(json.Unmarshal(answer, &status), status.Status)
	fmt.Println(c.Run(context.Background(), "cont", nil))
	<-c.Done() // QEMU has ended
}
