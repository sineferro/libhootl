// SPDX-License-Identifier: BSD-3-Clause

package gqlcall_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/libhootl/api/gqlcall"
	"github.com/sineferro/libhootl/api/gqlguard"
	"github.com/sineferro/libhootl/api/operator"
)

type house struct{}

func (*house) Lamps(ctx context.Context) []string {
	b := gqlguard.About[*gqlguard.Budget](ctx)
	if !b.Visit(1) {
		return nil
	}
	return []string{b.Text("hall")}
}

func Example() {
	schema := gqlguard.New(`type Query { lamps: [String!]! }`, &house{}, 1<<20)
	ask := func(ctx context.Context, text, operation string, variables map[string]any) (json.RawMessage, gqlcall.Moment, error) {
		// Run and Seq are those of the eventlog.Log that the changes of the API are of.
		now := gqlcall.Moment{Run: "A1", Now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), Seq: 7}
		data, err := schema.Ask(ctx, func(b *gqlguard.Budget) any { return b }, text, operation, variables)
		return data, now, err
	}
	api := operator.New(operator.Config{
		Info: huma.Info{Title: "lamps", Version: "v0"},
		Calls: gqlcall.Calls(gqlcall.Config{Summary: "Ask what there is", Text: "Answers a question in GraphQL.",
			Example: `{"query": "{lamps}"}`, Ask: ask}),
	})
	handler := gqlcall.Handler(api.Open())
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, gqlcall.Path, strings.NewReader(`{"query": "{lamps}"}`)))
	fmt.Println(w.Code, w.Body)
	// Output:
	// 200 {"data":{"lamps":["hall"]},"extensions":{"run":"A1","now":"2030-01-01T00:00:00Z","seq":7}}
}
