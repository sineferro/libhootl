// SPDX-License-Identifier: BSD-3-Clause

package redfish

import (
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

var errQuery = errors.New("redfish: the query cannot be read")

// Expand is the value of $expand. Kind says which references to replace: '.' those that are not in Links, '~' those in Links, '*'
// all. Levels says how deep.
type Expand struct {
	Kind   byte
	Levels int
}

// Query is the query of a request. A pointer is nil if the request does not have the parameter.
type Query struct {
	Expand *Expand
	// Select has the properties of $select, in the order of the request. A slash in one leads into an object.
	Select    []string
	Top, Skip *int
	Only      bool
	// Unknown says that there is a parameter with a $ that is not listed here, such as $filter. Redfish wants a service to refuse
	// it. Query does not have parameters without a $, such as excerpt: Redfish lets a service ignore those.
	Unknown bool
}

// ParseQuery reads a query, given without its question mark and with its escapes. It is an error if a parameter that Query has
// comes twice or has a value that it cannot have, if $select has over 256 properties, or if an escape is broken.
//
// Some HTTP libraries write only= for only, or an & at the end. ParseQuery accepts both.
func ParseQuery(raw string) (Query, error) {
	var q Query
	if raw = strings.TrimSuffix(raw, "&"); raw == "" {
		return q, nil
	}
	for part := range strings.SplitSeq(raw, "&") {
		name, value, _ := strings.Cut(part, "=")
		name, nameErr := decode(name)
		value, valueErr := decode(value)
		if name == "" || nameErr != nil || valueErr != nil || strings.Contains(name, "=") {
			return Query{}, errQuery
		}
		ok := true
		switch name {
		case "$expand":
			var e Expand
			e, ok = parseExpand(value)
			ok, q.Expand = ok && q.Expand == nil, &e
		case "$select":
			first := q.Select == nil
			q.Select, ok = parseSelect(value)
			ok = ok && first
		case "$top":
			ok = q.Top == nil && setCount(&q.Top, value)
		case "$skip":
			ok = q.Skip == nil && setCount(&q.Skip, value)
		case "only":
			ok = !q.Only && value == ""
			q.Only = true
		default:
			q.Unknown = q.Unknown || strings.HasPrefix(name, "$")
		}
		if !ok {
			return Query{}, errQuery
		}
	}
	return q, nil
}

// decode undoes the escapes of s once. A plus stays a plus.
func decode(s string) (string, error) {
	if !strings.Contains(s, "%") {
		return s, nil
	}
	return url.PathUnescape(s)
}

// maxSelect is how many properties a $select may have, and maxSegments how many names a path to one may have.
const (
	maxSelect   = 256
	maxSegments = 16
)

// setCount sets a count to the number in s.
func setCount(count **int, s string) bool {
	n, ok := parseCount(s)
	*count = &n
	return ok
}

// parseCount reads a number that has only digits, so no sign.
func parseCount(s string) (int, bool) {
	if s == "" || strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// parseExpand reads one of . ~ * and after it nothing or ($levels=n).
func parseExpand(s string) (Expand, bool) {
	if s == "" || strings.IndexByte(".~*", s[0]) < 0 {
		return Expand{}, false
	}
	e := Expand{Kind: s[0], Levels: 1}
	if len(s) == 1 {
		return e, true
	}
	digits, ok := strings.CutPrefix(s[1:], "($levels=")
	digits, closed := strings.CutSuffix(digits, ")")
	if !ok || !closed {
		return Expand{}, false
	}
	var counted bool
	e.Levels, counted = parseCount(digits)
	return e, counted && (digits[0] != '0' || len(digits) == 1)
}

// parseSelect reads properties with commas between them. None may be empty, come twice or hold a control character.
func parseSelect(s string) ([]string, bool) {
	if !utf8.ValidString(s) || strings.Count(s, ",") >= maxSelect {
		return nil, false
	}
	names := strings.Split(s, ",")
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if n == "" || seen[n] || strings.Count(n, "/") >= maxSegments ||
			strings.ContainsFunc(n, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return nil, false
		}
		seen[n] = true
	}
	return names, true
}

// CanonicalQuery returns a key for a query: two queries with the same parameters have the same key, whatever their order and
// escapes. An & at the end does not count. The key is only for comparing. It returns false if an escape is broken or stands for a
// control character.
func CanonicalQuery(raw string) (string, bool) {
	parts := strings.Split(strings.TrimSuffix(raw, "&"), "&")
	for i, p := range parts {
		name, value, has := strings.Cut(p, "=")
		name, nameErr := url.PathUnescape(name)
		value, valueErr := url.PathUnescape(value)
		if nameErr != nil || valueErr != nil || strings.ContainsFunc(name+value, func(c rune) bool { return c < ' ' }) {
			return "", false
		}
		parts[i] = name + "\x00" + value
		if has {
			parts[i] += "\x00="
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, "\x01"), true
}
