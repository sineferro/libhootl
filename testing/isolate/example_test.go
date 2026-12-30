// SPDX-License-Identifier: BSD-3-Clause

package isolate_test

import (
	"fmt"
	"net"

	"github.com/sineferro/libhootl/testing/isolate"
)

// A server that lets go of its port and takes it again.
func ExampleLoopback() {
	l, err := net.Listen("tcp", isolate.Loopback())
	if err != nil {
		fmt.Println(err)
		return
	}
	at := l.Addr().String()
	l.Close()
	l, err = net.Listen("tcp", at)
	fmt.Println(err)
	l.Close()
	// Output: <nil>
}
