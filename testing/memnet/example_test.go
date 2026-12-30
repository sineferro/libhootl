// SPDX-License-Identifier: BSD-3-Clause

package memnet_test

import (
	"context"
	"fmt"
	"io"

	"github.com/sineferro/libhootl/testing/memnet"
)

func Example() {
	var n memnet.Network
	l, _ := n.Listen("bmc.example:80")
	go func() {
		c, _ := l.Accept()
		_, _ = io.WriteString(c, "hello")
		c.Close()
	}()

	c, _ := n.Dial(context.Background(), "tcp", "bmc.example:80")
	said, _ := io.ReadAll(c)
	fmt.Printf("%s\n", said)
	l.Close()
	_, err := n.Dial(context.Background(), "tcp", "bmc.example:80")
	fmt.Println(err)
	// Output:
	// hello
	// dial tcp bmc.example:80: connect: connection refused
}
