// SPDX-License-Identifier: BSD-3-Clause

package redfish

import (
	"slices"
	"strings"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

// Ref is what a link refers to. Two links to the same thing have the same Key.
type Ref struct {
	// Key is the link without its fragment and without slashes at the end of its path. The query and all escapes stay as they
	// are. The key of a key is the key itself. If External is true, Key is the whole link.
	Key string
	// Fragment and Slash say that the link had a fragment, or slashes at the end of its path.
	Fragment, Slash bool
	// External says that the link names a host or a scheme, so it may lead to another service.
	External bool
}

// ParseRef reads the text of a link. It accepts any text.
func ParseRef(raw string) Ref {
	if hasScheme(raw) || strings.HasPrefix(raw, "//") {
		return Ref{Key: raw, External: true}
	}
	rest, _, fragment := strings.Cut(raw, "#")
	path, _, _ := strings.Cut(rest, "?")
	ref := Ref{Key: rest, Fragment: fragment}
	if trimmed := strings.TrimRight(path, "/"); trimmed != path && trimmed != "" {
		ref.Key, ref.Slash = trimmed+rest[len(path):], true
	}
	return ref
}

// Local returns a link without http:// or https:// and the host, for a service that writes its own address into its links. Any
// other link stays as it is.
func Local(link string) string {
	if scheme, rest, ok := strings.Cut(link, "://"); ok && (scheme == "http" || scheme == "https") {
		return strings.TrimLeftFunc(rest, func(r rune) bool { return r != '/' && r != '?' })
	}
	return link
}

// SamePath reports whether two links have the same path. It ignores queries, fragments and slashes at the end, as ParseRef does.
func SamePath(a, b string) bool {
	bare := func(link string) string {
		if i := strings.IndexAny(link, "?#"); i >= 0 {
			link = link[:i]
		}
		return strings.TrimRight(link, "/")
	}
	return bare(a) == bare(b)
}

// hasScheme reports whether raw starts with a scheme (RFC 3986) and a colon.
func hasScheme(raw string) bool {
	for i, c := range raw {
		switch {
		case c == ':':
			return i > 0
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
		case i > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.'):
		default:
			return false
		}
	}
	return false
}

// Reference returns where a reference leads: an object that has only an @odata.id, with a path that Inline would follow. It
// returns false for any other value.
func Reference(value []byte) (string, bool) {
	ms, err := jsondoc.Members(value)
	if err != nil || len(ms) != 1 || ms[0].Name != "@odata.id" {
		return "", false
	}
	target, ok := text(value, "/@odata.id")
	return target, ok && followed(target)
}

// followed reports whether p is an absolute path without a query, a fragment, and empty, . or .. segments, also where a dot is
// written as %2e. It may end in a slash.
func followed(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "?#") || strings.Contains(p, "//") {
		return false
	}
	return !slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool {
		s = strings.ReplaceAll(strings.ToLower(s), "%2e", ".")
		return s == "." || s == ".."
	})
}

// text returns the string that a body holds at a pointer. It returns false if there is no string, or the member comes twice.
func text(body []byte, pointer string) (string, bool) {
	f, err := jsondoc.Fields(body, pointer)
	v := f[pointer]
	return v.Text, err == nil && v.Count == 1 && v.IsText
}
