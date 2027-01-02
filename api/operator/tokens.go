// SPDX-License-Identifier: BSD-3-Clause

package operator

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// ReadOnly is the word of the refusal of a token that may only read, for a call that needs more.
const ReadOnly = "read-only"

// forReaders is the member of the document that says whether a token that may only read is enough for a call.
const forReaders = "x-read-only-token"

// Tokens are the tokens that Handler accepts. An empty token is never accepted.
type Tokens struct {
	// Admin returns the token that allows every call, as it is now. Handler calls it for each request.
	Admin func() string
	// Readers returns the tokens that may only read, as they are now. Handler calls it for each request that does not have
	// the token of Admin. nil means that there are none. It is not used if Config.ReadOnly is "".
	Readers func() []string
	// Reader changes the context of a request that has one of those tokens. nil leaves the context as it is.
	Reader func(context.Context) context.Context
}

// everything is the key in the context of a request that may do everything.
type everything struct{}

// MayDoEverything returns false in a call whose token may only read. Such a call may have to leave something out of its answer.
func MayDoEverything(ctx context.Context) bool { return ctx.Value(everything{}) != nil }

// Handler serves the API to clients that send one of the tokens. It panics if Config.Token is "", as the document then says that
// no token is needed, and if t.Admin is nil, as nobody could then do anything.
func (a *API) Handler(t Tokens) http.Handler {
	if a.config.Token == "" {
		panic("operator: the document of the API has no token: serve it by Open")
	}
	if t.Admin == nil {
		panic("operator: there is no token that may do everything")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.config.ReadOnly == "" {
			t.Readers = nil
		}
		ctx := r.Context()
		switch t.of(r) {
		case nobody:
			unauthorized(w)
			return
		case admin:
			ctx = context.WithValue(ctx, everything{}, true)
		case reader:
			if t.Reader != nil {
				ctx = t.Reader(ctx)
			}
		}
		a.serve(w, r.WithContext(ctx))
	})
}

// Admins serves h to the token of Admin alone, for what is no call of an API. A request with a token that may only read gets
// 403 with the reason ReadOnly, and any other one 401, as from Handler. t.Admin must not be nil.
func (t Tokens) Admins(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch t.of(r) {
		case nobody:
			unauthorized(w)
		case reader:
			w.Header().Set("Content-Type", jsonType)
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(Refusal{Status: http.StatusForbidden, Reason: ReadOnly}) // the client is gone
		case admin:
			h.ServeHTTP(w, r)
		}
	})
}

// whose is the token that a request has.
type whose int

const (
	nobody whose = iota
	admin
	reader
)

func (t Tokens) of(r *http.Request) whose {
	scheme, given, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	got := sha256.Sum256([]byte(given)) // the time must not tell the length either
	bears := strings.EqualFold(scheme, "Bearer") && given != ""
	everythings := sha256.Sum256([]byte(t.Admin()))
	is, reads := subtle.ConstantTimeCompare(got[:], everythings[:]), 0
	if bears && is == 0 && t.Readers != nil { // a slow file of readers must not delay the admin
		for _, token := range t.Readers() { // compare all, or the time would tell which one it was
			one := sha256.Sum256([]byte(token))
			reads |= subtle.ConstantTimeCompare(got[:], one[:])
		}
	}
	switch {
	case !bears || is|reads == 0:
		return nobody
	case is == 1:
		return admin
	}
	return reader
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	w.WriteHeader(http.StatusUnauthorized)
}

// Open serves the API without tokens: every client may do everything. Use it on a Unix socket, where the permissions of the file
// say who can connect. It panics if Config.Token is not "", as the document then says that a token is needed.
func (a *API) Open() http.Handler {
	if a.config.Token != "" {
		panic("operator: the document of the API has a token: serve it by Handler")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.serve(w, r.WithContext(context.WithValue(r.Context(), everything{}, true)))
	})
}

func (a *API) serve(w http.ResponseWriter, r *http.Request) {
	r.Header.Del("Content-Type")                             // a body is read as JSON, whatever curl -d says of it
	if at := r.URL.EscapedPath(); at != path.Clean("/"+at) { // a ServeMux would answer with a redirect
		a.noRoute(w, r)
		return
	}
	a.paths.ServeHTTP(w, r)
}

// guard makes a call refuse tokens that may only read, before the body is read.
func (a *API) guard(c *Call, op *huma.Operation) {
	if a.config.ReadOnly == "" || c.Readers {
		return
	}
	c.Refuses = append(slices.Clone(c.Refuses), Reason{http.StatusForbidden, ReadOnly, a.config.ReadOnly})
	op.Middlewares = append(op.Middlewares, func(h huma.Context, next func(huma.Context)) {
		if MayDoEverything(h.Context()) {
			next(h)
			return
		}
		h.SetHeader("Content-Type", jsonType)
		h.SetStatus(http.StatusForbidden)
		no := Refusal{Status: http.StatusForbidden, Reason: ReadOnly}
		a.write(h.BodyWriter(), c.refused(no)) //nolint:errcheck // it can be written
	})
}
