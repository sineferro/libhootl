// SPDX-License-Identifier: BSD-3-Clause

package jsondoc

import "strings"

var (
	escaper   = strings.NewReplacer("~", "~0", "/", "~1")
	unescaper = strings.NewReplacer("~1", "/", "~0", "~")
	escapes   = strings.NewReplacer("~0", "", "~1", "")
)

// Pointer returns the JSON pointer that these names and indexes make. Without any it is "", the whole document.
func Pointer(tokens ...string) string {
	var b strings.Builder
	for _, t := range tokens {
		b.WriteString("/" + Escape(t))
	}
	return b.String()
}

// Tokens returns the names and indexes of a JSON pointer, unescaped. It returns false if this is not a pointer, or if it goes
// deeper than a document may be nested.
func Tokens(pointer string) ([]string, bool) {
	if pointer == "" {
		return nil, true
	}
	if pointer[0] != '/' || strings.Count(pointer, "/") > maxDepth {
		return nil, false
	}
	tokens := strings.Split(pointer[1:], "/")
	for i, t := range tokens {
		if strings.Contains(escapes.Replace(t), "~") {
			return nil, false
		}
		tokens[i] = Unescape(t)
	}
	return tokens, true
}

// Escape returns a name as it stands in a pointer: ~ becomes ~0, and / becomes ~1.
func Escape(name string) string { return escaper.Replace(name) }

// Unescape reverses Escape. It leaves a ~ that is no escape as it is. Tokens checks for those.
func Unescape(token string) string { return unescaper.Replace(token) }
