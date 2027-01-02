// SPDX-License-Identifier: BSD-3-Clause

package service_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/redfish/service"
)

func FuzzHandler(f *testing.F) {
	for _, c := range [][3]string{
		{"GET", root, ""}, {"GET", strip + "?$expand=*($levels=6)", ""}, {"GET", outlet + "?$select=Links/BranchCircuit", ""},
		{"POST", sessions, `{"UserName":"eye","Password":"third-secret"}`}, {"POST", switching, `{"PowerState":"On"}`},
		{"PATCH", strip, `{"UserLabel":"x"}`}, {"DELETE", sessions + "/1", ""}, {"HEAD", accounts + "/1", ""},
		{"GET", root + "/$metadata", ""}, {"PUT", root + "/SessionService", "["},
	} {
		f.Add(c[0], c[1], c[2], true)
	}
	f.Fuzz(func(t *testing.T, method, target, body string, known bool) {
		path, query, _ := strings.Cut(target, "?")
		r := newRig(t)
		req := httptest.NewRequest(http.MethodGet, "/", strings.NewReader(body))
		req.Method, req.URL = method, &url.URL{Path: path, RawQuery: query}
		if known {
			req.SetBasicAuth("admin", "first-secret")
		}
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, req)
		if w.Code >= 500 && w.Code != 501 && w.Code != 503 && w.Code != 507 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if w.Body.Len() > service.MaxExpandBytes {
			t.Fatalf("%d bytes", w.Body.Len())
		}
		if strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") && method != http.MethodHead &&
			!json.Valid(w.Body.Bytes()) {
			t.Fatalf("not JSON: %s", w.Body)
		}
	})
}
