// SPDX-License-Identifier: BSD-3-Clause

package httpserver

import (
	"context"
	"net/http"
	"sync"
)

type callKey struct{}

// call is what MayWait needs of a request, found by its context.
type call struct {
	header  http.Header
	waiting chan struct{} // has one for each call that waits
}

// sharing gives every request what MayWait needs, for at most so many waiting calls.
func sharing(h http.Handler, most int) http.Handler {
	waiting := make(chan struct{}, most)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callKey{}, &call{w.Header(), waiting})))
	})
}

// MayWait asks whether a handler may keep its request open to wait for something, such as the next event. The calls that wait
// may take half of the places at most, so they alone cannot shut out the other calls.
//
// If ok is true, the handler calls done when it has finished waiting. If ok is false, it answers at once with an error, such as
// 503 Service Unavailable. An empty success would make the client ask again without a pause. The server then closes the
// connection, so the handler must not have sent its header yet.
//
// The context is the one of the request, or one made from it. With any other context, ok is always true.
func MayWait(ctx context.Context) (done func(), ok bool) {
	c, is := ctx.Value(callKey{}).(*call)
	if !is {
		return func() {}, true
	}
	select {
	case c.waiting <- struct{}{}:
		return sync.OnceFunc(func() { <-c.waiting }), true
	default:
		c.header.Set("Connection", "close") // the client would keep its place while it asks again and again
		return func() {}, false
	}
}
