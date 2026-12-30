// SPDX-License-Identifier: BSD-3-Clause

package gqlguard

import (
	"encoding/json"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// ContentType is the media type that GraphQL has for its answers over HTTP.
const ContentType = "application/graphql-response+json"

const jsonType = "application/json"

// OverHTTP wraps next, a handler that answers questions, so that its answers have the form of GraphQL over HTTP. Each body gets
// the type ContentType if the client accepts that, and application/json otherwise.
//
// GraphQL wants a refusal, which is any status from 400 on, to have a body with a member errors, such as Mistakes. If next writes
// that member itself, pass nil for refusal. Otherwise refusal makes the body: it gets the status and the body that next wrote,
// and returns a value for JSON, or nil for no body.
func OverHTTP(next http.Handler, refusal func(r *http.Request, status int, body []byte) any) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := &writer{ResponseWriter: w, own: wantsGraphQL(strings.Join(r.Header.Values("Accept"), ","))}
		next.ServeHTTP(q, r)
		if q.refused == 0 {
			return
		}
		if refusal == nil {
			if len(q.body) > 0 {
				q.typed()
			}
			w.WriteHeader(q.refused)
			w.Write(q.body) //nolint:errcheck // the client may have gone
			return
		}
		is := refusal(r, q.refused, q.body)
		if is == nil {
			w.WriteHeader(q.refused)
			return
		}
		b, err := json.Marshal(is)
		if err != nil {
			panic(err) // the program's own type
		}
		q.typed()
		w.Header().Del("Content-Length")
		w.WriteHeader(q.refused)
		w.Write(append(b, '\n')) //nolint:errcheck // the client may have gone
	})
}

// wantsGraphQL says whether a client names GraphQL's type, and wants JSON's no more than that.
func wantsGraphQL(accept string) bool {
	its, plain, closest := 0., 0., 0
	for one := range strings.SplitSeq(accept, ",") {
		name, with, err := mime.ParseMediaType(one)
		if err != nil {
			continue
		}
		q := 1.
		if text, is := with["q"]; is {
			q, _ = strconv.ParseFloat(text, 64) //nolint:errcheck // 0 for none
		}
		if name == ContentType {
			its = q
		}
		if near := 1 + slices.Index([]string{"*/*", "application/*", jsonType}, name); near > closest {
			plain, closest = q, near
		}
	}
	return its > 0 && its >= plain
}

type writer struct {
	http.ResponseWriter
	own     bool // answer with GraphQL's type
	begun   bool
	refused int // the status of a refusal, 0 for none
	body    []byte
}

// Unwrap is for http.ResponseController, by which a body has its time.
func (w *writer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *writer) WriteHeader(status int) {
	if status >= http.StatusBadRequest {
		w.refused = status
		return
	}
	w.begun = true
	w.typed()
	w.ResponseWriter.WriteHeader(status)
}

func (w *writer) Write(b []byte) (int, error) {
	if !w.begun && w.refused == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.refused == 0 {
		return w.ResponseWriter.Write(b)
	}
	w.body = append(w.body, b...)
	return len(b), nil
}

func (w *writer) typed() {
	if w.own {
		w.Header().Set("Content-Type", ContentType)
		return
	}
	w.Header().Set("Content-Type", jsonType)
}
