// SPDX-License-Identifier: BSD-3-Clause

package operator

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const readerToken = "a-reader"

func forReadersToo() Config {
	c := testConfig()
	c.ReadOnly = "It may only read."
	c.Calls[1].Readers = true // GET of the lamps
	c.Calls = append(c.Calls, Call{Method: "GET", Path: "/v0/me", ID: "me", Readers: true,
		Do: Gives(func(ctx context.Context, _ *struct{}) (bool, error) { return MayDoEverything(ctx), nil })})
	return c
}

func TestReaders(t *testing.T) {
	asked := 0
	readers := Tokens{Admin: always(testToken), Readers: func() []string { asked++; return []string{"another", readerToken, ""} }}
	for _, c := range []struct {
		name, token, method, path, body string
		status                          int
		answer                          string
	}{
		{"what is for readers", readerToken, "GET", "/v0/lamps", "", 200, `{"for":0,"max":7}`},
		{"what is not", readerToken, "PUT", "/v0/lamps", `{"name": "a", "on": true}`, 403, `{"reason":"read-only"}`},
		{"with a body that is none", readerToken, "PUT", "/v0/lamps", `{`, 403, `{"reason":"read-only"}`},
		{"no such path", readerToken, "GET", "/v0/nothing", "", 404, `{"reason":"no-route"}`},
		{"the call knows a reader", readerToken, "GET", "/v0/me", "", 200, `false`},
		{"and the admin", testToken, "GET", "/v0/me", "", 200, `true`},
		{"who may do all", testToken, "PUT", "/v0/lamps", `{"name": "a", "on": true}`, 200, `{"name":"a","on":true}`},
		{"a token of nobody", "a-stranger", "GET", "/v0/lamps", "", 401, ""},
		{"an empty one", "", "GET", "/v0/lamps", "", 401, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked = 0
			r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
			r.Header.Set("Authorization", "Bearer "+c.token)
			w := httptest.NewRecorder()
			New(forReadersToo()).Handler(readers).ServeHTTP(w, r)
			if w.Code != c.status || strings.TrimSpace(w.Body.String()) != c.answer {
				t.Errorf("%d %s, want %d %s", w.Code, w.Body, c.status, c.answer)
			}
			if want := c.token != testToken && c.token != ""; (asked == 1) != want {
				t.Errorf("the readers' tokens were asked for %d times", asked)
			}
		})
	}
	// Every refusal is written in the program's own way.
	own := forReadersToo()
	own.Write = func(w io.Writer, _ any) error { _, err := io.WriteString(w, "own"); return err }
	r := httptest.NewRequest("PUT", "/v0/lamps", nil)
	r.Header.Set("Authorization", "Bearer "+readerToken)
	w := httptest.NewRecorder()
	if New(own).Handler(readers).ServeHTTP(w, r); w.Code != http.StatusForbidden || w.Body.String() != "own" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	// An API that says nothing of readers has none, whatever it is given.
	r = httptest.NewRequest("GET", "/v0/lamps", nil)
	r.Header.Set("Authorization", "Bearer "+readerToken)
	w = httptest.NewRecorder()
	New(testConfig()).Handler(readers).ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("a reader of an API that knows none gets %d", w.Code)
	}
}

func TestReaderHasItsContext(t *testing.T) {
	type key struct{}
	c := forReadersToo()
	c.Calls[len(c.Calls)-1].Do = Gives(func(ctx context.Context, _ *struct{}) (bool, error) {
		return ctx.Value(key{}) != nil, nil
	})
	h := New(c).Handler(Tokens{Admin: always(testToken), Readers: func() []string { return []string{readerToken} },
		Reader: func(ctx context.Context) context.Context { return context.WithValue(ctx, key{}, true) }})
	for token, want := range map[string]string{readerToken: "true", testToken: "false"} {
		r := httptest.NewRequest("GET", "/v0/me", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		if h.ServeHTTP(w, r); w.Body.String() != want {
			t.Errorf("%s: %s, want %s", token, w.Body, want)
		}
	}
}

// An API is served as its document says: without a token, or with one.
func TestOpen(t *testing.T) {
	c := testConfig()
	c.Token = ""
	c.Calls = append(c.Calls, Call{Method: "GET", Path: "/v0/me", ID: "me",
		Do: Gives(func(ctx context.Context, _ *struct{}) (bool, error) { return MayDoEverything(ctx), nil })})
	open, closed := New(c), New(testConfig())
	w := httptest.NewRecorder()
	if open.Open().ServeHTTP(w, httptest.NewRequest("GET", "/v0/me", nil)); w.Code != 200 || w.Body.String() != "true" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	for a, tells := range map[*API]bool{open: false, closed: true} {
		d := a.Document()
		for what, of := range map[string]any{
			"security": at(d, "security"),
			"scheme":   at(d, "components", "securitySchemes"),
			"401":      at(d, "paths", "/v0/lamps", "get", "responses", "401"),
		} {
			if (of != nil) != tells {
				t.Errorf("with a token: %v. The document has of its %s: %v", tells, what, of)
			}
		}
	}
	for name, serve := range map[string]func(){
		"Open with a token":        func() { closed.Open() },
		"Handler without a token":  func() { open.Handler(Tokens{Admin: always(testToken)}) },
		"Handler without an admin": func() { closed.Handler(Tokens{}) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s is not as the document says", name)
				}
			}()
			serve()
		}()
	}
}

func TestReadersInTheDocument(t *testing.T) {
	paths := New(forReadersToo()).Document().(map[string]any)["paths"].(map[string]any)
	for method, want := range map[string]bool{"get": true, "put": false} {
		op := paths["/v0/lamps"].(map[string]any)[method].(map[string]any)
		no, _ := op["responses"].(map[string]any)["403"].(map[string]any)
		if op[forReaders] != want || (no == nil) != want {
			t.Errorf("%s is for readers: %v, and its refusal is %v", method, op[forReaders], no)
		}
		if no != nil && !strings.Contains(no["description"].(string), "`read-only`: It may only read.") {
			t.Errorf("the refusal is told as %v", no["description"])
		}
	}
	op := New(testConfig()).Document().(map[string]any)["paths"].(map[string]any)["/v0/lamps"].(map[string]any)["get"]
	if _, is := op.(map[string]any)[forReaders]; is {
		t.Error("an API without readers tells of them")
	}
}

// An API without calls for readers has nothing to settle while it answers: many requests at once share its tokens.
func TestManyAtOnceWithoutReaders(t *testing.T) {
	c := testConfig()
	c.ReadOnly = ""
	h := New(c).Handler(Tokens{Admin: always(testToken), Readers: func() []string { return []string{"a-token-that-reads"} }})
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/none", nil)
			r.Header.Set("Authorization", "Bearer a-token-that-reads")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("a token that may only read gets %d", w.Code)
			}
		})
	}
	all.Wait()
}
