// SPDX-License-Identifier: BSD-3-Clause

package gqlguard

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOverHTTP(t *testing.T) {
	const own, plain = ContentType, jsonType
	for _, c := range []struct {
		name, accept string
		status       int
		body         string
		kind, want   string
	}{
		{"an answer", "", 200, `{"data":{}}`, plain, `{"data":{}}`},
		{"for a client that wants GraphQL's", own, 200, `{"data":{}}`, own, `{"data":{}}`},
		{"before JSON", own + ", application/json;q=0.9", 200, `{}`, own, `{}`},
		{"after JSON", own + ";q=0.5, application/json", 200, `{}`, plain, `{}`},
		{"as much as anything", "*/*, " + own, 200, `{}`, own, `{}`},
		{"not at all", own + ";q=0", 200, `{}`, plain, `{}`},
		{"what is no type", "nonsense;;, " + own, 200, `{}`, own, `{}`},
		{"with no status", own, 0, `{}`, own, `{}`},
		{"a refusal", "", 400, `no`, plain, `{"errors":"no","status":400}` + "\n"},
		{"in GraphQL's", own, 400, `no`, own, `{"errors":"no","status":400}` + "\n"},
		{"one of which nothing was written", "", 405, ``, plain, `{"errors":"","status":405}` + "\n"},
		{"one to leave without a body", own, 401, ``, "", ``},
	} {
		next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Kept", "yes")
			if c.status != 0 {
				w.WriteHeader(c.status)
			}
			if c.body != "" {
				io.WriteString(w, c.body)
			}
		})
		r := httptest.NewRequest("POST", "/", nil)
		r.Header.Set("Accept", c.accept)
		w := httptest.NewRecorder()
		OverHTTP(next, func(_ *http.Request, status int, body []byte) any {
			if status == 401 {
				return nil
			}
			return map[string]any{"errors": string(body), "status": status}
		}).ServeHTTP(w, r)
		if w.Code != max(c.status, 200) && c.status != 0 || w.Body.String() != c.want ||
			w.Header().Get("Content-Type") != c.kind || w.Header().Get("X-Kept") != "yes" {
			t.Errorf("%s: %d %v %q", c.name, w.Code, w.Header(), w.Body)
		}
	}
}

// A handler that writes its refusals in GraphQL's form has them kept, but for their type.
func TestOverHTTPKeepsARefusal(t *testing.T) {
	for _, c := range []struct {
		status           int
		body, kind, want string
	}{{400, `{"errors":[]}`, ContentType, `{"errors":[]}`}, {401, ``, "", ``}} {
		next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			io.WriteString(w, c.body)
		})
		r := httptest.NewRequest("POST", "/", nil)
		r.Header.Set("Accept", ContentType)
		w := httptest.NewRecorder()
		OverHTTP(next, nil).ServeHTTP(w, r)
		if w.Code != c.status || w.Body.String() != c.want || w.Header().Get("Content-Type") != c.kind {
			t.Errorf("%d: %d %v %q", c.status, w.Code, w.Header(), w.Body)
		}
	}
}
