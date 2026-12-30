// SPDX-License-Identifier: BSD-3-Clause

package operator_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/libhootl/api/operator"
)

type lamp struct {
	Room string `json:"room" doc:"Where it is."`
	On   bool   `json:"on" doc:"Whether it is lit."`
}

func Example() {
	api := operator.New(operator.Config{
		Info: huma.Info{Title: "lamps", Version: "v0"}, Token: "The token of the file admin.token.",
		Calls: []operator.Call{{
			Method: http.MethodGet, Path: "/v0/lamps", ID: "list-lamps", Summary: "The lamps",
			Do: operator.Gives(func(context.Context, *struct{}) ([]lamp, error) { return []lamp{{"hall", true}}, nil }),
		}},
	})
	handler := api.Handler(operator.Tokens{Admin: func() string { return "a-token-of-the-admin" }})
	for _, token := range []string{"a-token-of-the-admin", "another"} {
		r := httptest.NewRequest(http.MethodGet, "/v0/lamps", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		fmt.Println(w.Code, w.Body)
	}
	// Output:
	// 200 [{"room":"hall","on":true}]
	// 401
}
