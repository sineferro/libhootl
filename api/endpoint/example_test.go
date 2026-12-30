// SPDX-License-Identifier: BSD-3-Clause

package endpoint_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/libhootl/api/endpoint"
	"github.com/sineferro/libhootl/api/operator"
)

func Example() {
	dir, err := os.MkdirTemp("", "")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	api := operator.New(operator.Config{
		Info: huma.Info{Title: "lamps", Version: "v0"}, Token: "The token of the file token.",
		Calls: []operator.Call{{
			Method: http.MethodGet, Path: "/v0/lamps", ID: "list-lamps", Summary: "The lamps",
			Do: operator.Gives(func(context.Context, *struct{}) ([]string, error) { return []string{"hall"}, nil }),
		}},
	})

	// What a program does: open, start its work, print the line, serve.
	server, err := endpoint.Open(endpoint.Config{Address: "127.0.0.1:0", TokenFile: filepath.Join(dir, "token")})
	if err != nil {
		panic(err) // or return it: it has the exit code of the program
	}
	ready := server.Ready() // json.NewEncoder(os.Stdout).Encode(ready)
	ctx, end := context.WithCancel(context.Background())
	over := make(chan error)
	go func() { over <- server.Serve(ctx, api.Handler(server.Tokens())) }()

	// What its client does.
	token, err := os.ReadFile(ready.TokenFile)
	if err != nil {
		panic(err)
	}
	r, err := http.NewRequest(http.MethodGet, ready.API+"/v0/lamps", nil)
	if err != nil {
		panic(err)
	}
	r.Header.Set("Authorization", "Bearer "+string(token[:len(token)-1]))
	answer, err := http.DefaultClient.Do(r)
	if err != nil {
		panic(err)
	}
	defer answer.Body.Close()
	text, _ := io.ReadAll(answer.Body)
	fmt.Println(answer.StatusCode, string(text))

	end()
	fmt.Println(<-over)
	// Output:
	// 200 ["hall"]
	// <nil>
}
