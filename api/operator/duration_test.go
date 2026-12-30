// SPDX-License-Identifier: BSD-3-Clause

package operator

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/clock/duration"
)

// A length of time is read in a body and in a query, and the document describes it in both.
func TestDuration(t *testing.T) {
	type nap struct {
		For *duration.Duration `json:"for" doc:"How long."`
	}
	type ofNap struct {
		Most duration.Duration `query:"most" doc:"How long at most."`
	}
	c := testConfig()
	c.Mend, c.Words = nil, nil
	c.Calls = []Call{
		{Method: "POST", Path: "/v0/nap", ID: "nap", Example: `{"for": "20m"}`,
			Do: Gives(func(_ context.Context, in *Body[nap]) (duration.Duration, error) { return *in.Body.For, nil })},
		{Method: "GET", Path: "/v0/naps", ID: "naps", Refuses: []Reason{{400, BadBody, ""}},
			Do: Gives(func(_ context.Context, in *ofNap) (duration.Duration, error) { return in.Most, nil })},
	}
	a := New(c)
	want := map[string]any{"type": "string", "pattern": duration.Pattern, "examples": []any{"30s"},
		"patternDescription": "a length of time, such as 30s"}
	body := at(a.Document(), "components", "schemas", "Nap", "properties", "for")
	delete(body.(map[string]any), "description")
	query := at(a.Document(), "paths", "/v0/naps", "get", "parameters").([]any)[0]
	for where, got := range map[string]any{"a body": body, "a query": at(query, "schema")} {
		if !reflect.DeepEqual(got, want) {
			t.Errorf("in %s the document has %v", where, got)
		}
	}
	h := a.Handler(Tokens{Admin: always(testToken)})
	for _, c := range []struct {
		method, path, body string
		status             int
		answer             string
	}{
		{"POST", "nap", `{"for": "90m"}`, 200, `"1h30m"`},
		{"POST", "nap", `{"for": "long"}`, 400,
			`{"reason":"bad-body","detail":"for: expected string to be a length of time, such as 30s"}`},
		{"POST", "nap", `{"for": "20"}`, 400,
			`{"reason":"bad-body","detail":"for: expected string to be a length of time, such as 30s"}`},
		{"POST", "nap", `{"for": 20}`, 400, `{"reason":"bad-body","detail":"for: expected string"}`},
		{"POST", "nap", `{"for": null}`, 400, `{"reason":"bad-body","detail":"expected required property for to be present"}`},
		{"POST", "nap", `{"for": "20s", "or": "1s"}`, 400,
			`{"reason":"bad-body","detail":"there is a member that this call does not have"}`},
		{"GET", "naps?most=1h0m0s", "", 200, `"1h"`},
		{"GET", "naps", "", 200, `"0s"`},
		{"GET", "naps?most=20", "", 400,
			`{"reason":"bad-body","detail":"most: expected string to be a length of time, such as 30s"}`},
		{"GET", "naps?most=", "", 400, `{"reason":"bad-body","detail":"most: expected one value"}`},
	} {
		r := httptest.NewRequestWithContext(t.Context(), c.method, "/v0/"+c.path, strings.NewReader(c.body))
		r.Header.Set("Authorization", "Bearer "+testToken)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.status || w.Body.String() != c.answer {
			t.Errorf("%s %s %s: %d %s, want %d %s", c.method, c.path, c.body, w.Code, w.Body, c.status, c.answer)
		}
	}
}
