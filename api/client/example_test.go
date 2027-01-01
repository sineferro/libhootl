// SPDX-License-Identifier: BSD-3-Clause

package client_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/sineferro/libhootl/api/client"
)

// Lamps is what a program exports for its users: a method for each call.
type Lamps struct{ api *client.Client }

type Lamp struct {
	Room string `json:"room"`
	On   bool   `json:"on"`
}

func (l Lamps) All(ctx context.Context) ([]Lamp, error) {
	return client.Get[[]Lamp](ctx, l.api, "/v0/lamps", nil)
}

func (l Lamps) Switch(ctx context.Context, lamp Lamp) error {
	return l.api.Do(ctx, client.Call{Method: http.MethodPost, Path: "/v0/lamp/switch", Body: lamp}, nil)
}

func Example() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			io.WriteString(w, `[{"room":"hall","on":true}]`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"reason":"no-lamp","detail":"\"cellar\""}`)
	}))
	defer server.Close()

	// The address is what the program prints once it is ready.
	api, err := client.Dial(client.Config{Address: server.URL, Token: func() string { return "a-token-of-the-admin" }})
	if err != nil {
		panic(err)
	}
	defer api.Close()
	lamps := Lamps{api}
	fmt.Println(lamps.All(context.Background()))
	err = lamps.Switch(context.Background(), Lamp{"cellar", true})
	fmt.Println(err)
	if no, is := errors.AsType[*client.Refusal](err); is {
		fmt.Println(no.Reason, no.Detail)
	}
	// Output:
	// [{hall true}] <nil>
	// POST /v0/lamp/switch: refused: 404 no-lamp
	// no-lamp "cellar"
}
