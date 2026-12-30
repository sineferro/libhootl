// SPDX-License-Identifier: BSD-3-Clause

package httpserver_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/sineferro/libhootl/net/httpserver"
)

func Example() {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	ctx, end := context.WithCancel(context.Background())
	over := make(chan error)
	go func() {
		over <- httpserver.Serve(ctx, l, httpserver.Config{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "all is well") }),
			Grace:   2 * time.Second,
		})
	}()

	answer, err := http.Get("http://" + l.Addr().String())
	if err != nil {
		panic(err)
	}
	defer answer.Body.Close()
	text, _ := io.ReadAll(answer.Body)
	fmt.Println(string(text))

	end()
	fmt.Println(<-over)
	// Output:
	// all is well
	// <nil>
}
