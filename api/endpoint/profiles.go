// SPDX-License-Identifier: BSD-3-Clause

package endpoint

import (
	"net/http"
	"net/http/pprof"
	"strings"
)

// below is where the profiles are, as the tools of Go expect them.
const below = "/debug/pprof/"

// profiled serves Go's profiles before the program's own handler. They may show what is in memory, so only the token that may
// do everything gets them. The command line is not served: it may have what is secret.
func (s *Server) profiled(handler http.Handler) http.Handler {
	mux := http.NewServeMux() // pprof registers itself on the default one too, which nothing here serves
	mux.HandleFunc(below, pprof.Index)
	mux.HandleFunc(below+"cmdline", http.NotFound)
	mux.HandleFunc(below+"profile", pprof.Profile)
	mux.HandleFunc(below+"symbol", pprof.Symbol)
	mux.HandleFunc(below+"trace", pprof.Trace)
	var profiles http.Handler = mux
	if s.admin != nil {
		profiles = s.Tokens().Admins(mux)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, below) {
			profiles.ServeHTTP(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	})
}
