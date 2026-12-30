// SPDX-License-Identifier: BSD-3-Clause

package wire_test

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/sineferro/libhootl/net/wire"
)

func Example() {
	r, err := wire.ReadRequest(bufio.NewReader(strings.NewReader("GET /a%2Fb HTTP/1.1\r\nhost: bmc\r\nX-b: 1\r\nx-B: 2\r\n\r\n")))
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(r.Method, r.Target)
	for _, h := range r.Headers {
		fmt.Printf("%q\n", h.Raw)
	}
	var sent strings.Builder
	err = wire.WriteResponse(&sent, &wire.Response{Status: 200, Reason: "Fine",
		Headers: []wire.Header{{Name: "content-LENGTH", Value: "2"}}, Body: []byte("ok")})
	fmt.Printf("%q, %v\n", sent.String(), err)
	// Output:
	// GET /a%2Fb
	// "host: bmc"
	// "X-b: 1"
	// "x-B: 2"
	// "HTTP/1.1 200 Fine\r\ncontent-LENGTH: 2\r\n\r\nok", <nil>
}
