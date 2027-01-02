// SPDX-License-Identifier: BSD-3-Clause

package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/redfish"
)

// readQuery reads the query of a request, and says why it is refused.
func readQuery(raw string) (redfish.Query, *Problem) {
	q, err := redfish.ParseQuery(raw)
	seen := map[string]bool{}
	for part := range strings.SplitSeq(raw, "&") {
		name, _, _ := strings.Cut(part, "=")
		if decoded, unescaped := url.PathUnescape(name); unescaped == nil {
			name = decoded
		}
		one, wrong := redfish.ParseQuery(part)
		switch {
		case wrong != nil:
			return q, problem(http.StatusBadRequest, "QueryParameterValueError", name)
		case one.Unknown || one.Top != nil || one.Skip != nil:
			return q, problem(http.StatusNotImplemented, "QueryParameterUnsupported", name)
		case seen[name] && strings.HasPrefix(name, "$"):
			return q, problem(http.StatusBadRequest, "QueryCombinationInvalid")
		}
		seen[name] = true
	}
	switch {
	case err != nil: // two parameters that only together are wrong
		return q, problem(http.StatusBadRequest, "QueryCombinationInvalid")
	case q.Expand != nil && q.Expand.Levels > MaxExpandLevels:
		return q, problem(http.StatusBadRequest, "QueryParameterOutOfRange",
			strconv.Itoa(q.Expand.Levels), "$levels", "0-"+strconv.Itoa(MaxExpandLevels))
	}
	return q, nil
}

// wanted are the properties of a $select, by name, with what is wanted of each. nil is all of it.
type wanted map[string]wanted

// selected returns the object in body with the properties that names has, and with its annotations.
func selected(body []byte, names []string) []byte {
	want := wanted{}
	for _, path := range names {
		at, rest := want, path
		for {
			name, below, deeper := strings.Cut(rest, "/")
			inner, named := at[name]
			switch {
			case !deeper:
				at[name] = nil
			case !named:
				inner = wanted{}
				at[name] = inner
			}
			if !deeper || inner == nil {
				break
			}
			at, rest = inner, below
		}
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber() // a number stays as the resource wrote it
	var v any
	if dec.Decode(&v) != nil {
		return body
	}
	out, err := json.Marshal(cut(v, want))
	if err != nil {
		return body
	}
	return out
}

func cut(v any, want wanted) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for name, value := range v {
			base, _, annotation := strings.Cut(name, "@")
			inner, named := want[base]
			switch {
			case annotation && base == "" || named && (inner == nil || annotation):
				out[name] = value
			case named:
				out[name] = cut(value, inner)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = cut(e, want)
		}
		return out
	}
	return v
}
