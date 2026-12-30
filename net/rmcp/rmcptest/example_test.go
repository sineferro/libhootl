// SPDX-License-Identifier: BSD-3-Clause

package rmcptest_test

import (
	"context"
	"fmt"
	"net"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/net/rmcp"
	"github.com/sineferro/libhootl/net/rmcp/rmcptest"
)

// A test opens a session with the server under test and runs a command in it.
func Example() {
	conn, err := net.Dial("udp", "127.0.0.1:623")
	if err != nil {
		fmt.Println(err)
		return
	}
	console := rmcptest.New(conn, clock.Real(), []byte("the same seed makes the same datagrams"))
	defer console.Close()
	ctx := context.Background()
	suite, _ := rmcp.LookupSuite(17)
	role := rmcp.Role(rmcp.PrivilegeOperator)
	s, err := console.Login(ctx, rmcptest.Login{Suite: suite, Role: role, User: "operator", Password: "a password"})
	if err != nil {
		fmt.Println(err)
		return
	}
	const application, getDeviceID = 0x06, 0x01
	answer, err := s.Command(ctx, application, getDeviceID)
	fmt.Printf("% x, %v\n", answer.Data, err)
	fmt.Println(s.Close(ctx))
}
