// SPDX-License-Identifier: BSD-3-Clause

package gqlcall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/libhootl/api/gqlguard"
	"github.com/sineferro/libhootl/api/operator"
)

var (
	noon    = time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	group   = []*huma.Tag{{Name: "Run"}}
	errLost = errors.New("lost")
)

// handler is an API with the calls, and one more.
func handler(ask Asker) http.Handler {
	calls := append(Calls(Config{Group: "Run", Summary: "Ask", Text: "It answers.", Example: `{"query": "{lamp}"}`, Ask: ask}),
		operator.Call{Method: "GET", Path: "/v0/lamp", ID: "lamp", Group: "Run", Summary: "The lamp", Readers: true,
			Do: operator.Gives(func(context.Context, *struct{}) (string, error) { return "on", nil })})
	return Handler(operator.New(operator.Config{Info: huma.Info{Title: "lamps", Version: "v0"}, Token: "One.",
		ReadOnly: "Another.", Groups: group, Calls: calls}).Handler(operator.Tokens{Admin: func() string { return "admin" },
		Readers: func() []string { return []string{"reader"} }}))
}

func send(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	r.Header.Set("Authorization", "Bearer reader")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func post(body string) *http.Request {
	return httptest.NewRequest("POST", Path, strings.NewReader(body))
}

func get(query url.Values) *http.Request {
	return httptest.NewRequest("GET", Path+"?"+query.Encode(), nil)
}

// echo answers with what it was asked.
func echo(_ context.Context, text, operation string, variables map[string]any) (json.RawMessage, Moment, error) {
	b, err := json.Marshal([]any{text, operation, variables})
	return json.RawMessage(`{"asked":` + string(b) + `}`), Moment{"r1", noon, 7}, err
}

func TestAnswers(t *testing.T) {
	h := handler(echo)
	for name, x := range map[string]struct {
		r    *http.Request
		want string
	}{
		"by POST": {post(`{"query": "q", "operationName": "o", "variables": {"a": 1}, "extensions": {"b": 2}}`),
			`["q","o",{"a":1}]`},
		"by GET": {get(url.Values{"query": {"q"}, "operationName": {"o"}, "variables": {`{"a": 1}`}}),
			`["q","o",{"a":1}]`},
		"the question alone by GET": {get(url.Values{"query": {"q"}}), `["q","",null]`},
	} {
		want := `{"data":{"asked":` + x.want + `},"extensions":{"run":"r1","now":"2030-01-01T12:00:00Z","seq":7}}`
		if w := send(h, x.r); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestRefusals(t *testing.T) {
	failing := func(err error) Asker {
		return func(context.Context, string, string, map[string]any) (json.RawMessage, Moment, error) {
			return nil, Moment{}, err
		}
	}
	const q = `{"query": "q"}`
	mistakes := gqlguard.Mistakes{{Message: "no lamp", Locations: []gqlguard.Location{{Line: 1, Column: 2}}}}
	for name, x := range map[string]struct {
		ask    Asker
		r      *http.Request
		status int
		want   string
	}{
		"a question that does not fit": {failing(mistakes), post(q), 400,
			`{"reason":"bad-question","errors":[{"message":"no lamp","locations":[{"line":1,"column":2}]}]}`},
		"too deep": {failing(fmt.Errorf("x: %w", gqlguard.ErrDeep)), post(q), 400,
			`{"reason":"too-deep","errors":[{"message":"The question has more than 16 fields within one another."}]}`},
		"too much": {failing(gqlguard.ErrMuch), post(q), 400,
			`{"reason":"too-much","errors":[{"message":"The question asks for more than one question may."}]}`},
		"switched off": {nil, post(q), 404,
			`{"reason":"graphql-off","errors":[{"message":"No questions are answered here."}]}`},
		"switched off, by GET": {nil, get(url.Values{"query": {"q"}}), 404,
			`{"reason":"graphql-off","errors":[{"message":"No questions are answered here."}]}`},
		"variables that are no object": {echo, get(url.Values{"query": {"q"}, "variables": {"[]"}}), 400,
			`{"reason":"bad-body","detail":"variables: expected a JSON object","errors":[{"message":` +
				`"variables: expected a JSON object"}]}`},
		"a body without a question": {echo, post(`{}`), 400,
			`{"reason":"bad-body","detail":"expected required property query to be present","errors":[{"message":` +
				`"expected required property query to be present"}]}`},
		"a method that nobody takes": {echo, httptest.NewRequest("PUT", Path, nil), 405,
			`{"reason":"no-method","errors":[{"message":"It was refused: no-method."}]}`},
		"a fault": {failing(errLost), post(q), 500,
			`{"reason":"internal-error","errors":[{"message":"It was refused: internal-error."}]}`},
	} {
		if w := send(handler(x.ask), x.r); w.Code != x.status || strings.TrimSpace(w.Body.String()) != x.want {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

// Who asks while the program ends is told so, whatever became of the question.
func TestTheEndOfTheProgram(t *testing.T) {
	ctx, end := context.WithCancel(t.Context())
	h := handler(func(ctx context.Context, _, _ string, _ map[string]any) (json.RawMessage, Moment, error) {
		end()
		return nil, Moment{}, ctx.Err()
	})
	w := send(h, post(`{"query": "q"}`).WithContext(ctx))
	if w.Code != 503 || !strings.HasPrefix(w.Body.String(), `{"reason":"stopping","errors":[`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestTheTypeOfAnAnswer(t *testing.T) {
	h := handler(echo)
	for path, want := range map[string]string{Path + "?query=q": gqlguard.ContentType, "/v0/lamp": "application/json"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Accept", gqlguard.ContentType)
		if w := send(h, r); w.Code != 200 || w.Header().Get("Content-Type") != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Header().Get("Content-Type"))
		}
	}
	w := httptest.NewRecorder()
	if h.ServeHTTP(w, post("")); w.Code != 401 || w.Body.Len() != 0 {
		t.Errorf("without a token: %d %s", w.Code, w.Body)
	}
}
