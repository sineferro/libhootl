// SPDX-License-Identifier: BSD-3-Clause

package jsondoc

import (
	"bytes"
	"encoding/json/jsontext"
	"io"
	"slices"
)

// maxDepth is how many objects and arrays may be open at once.
const maxDepth = 64

// reader reads a document by the rules of this package. All functions read with it, so the rules are only here: a document is one
// JSON value, it is nested at most maxDepth deep, and it has no fault but those that the function allows.
type reader struct{ dec *jsontext.Decoder }

func open(doc []byte, allowed ...Fault) reader {
	// The decoder reads a buffer in place. Any other reader it would copy.
	return reader{jsontext.NewDecoder(bytes.NewBuffer(doc),
		jsontext.AllowDuplicateNames(slices.Contains(allowed, DuplicateName)),
		jsontext.AllowInvalidUTF8(slices.Contains(allowed, InvalidText)))}
}

// peek returns the kind of the next token, or 0 if there is none that can be read.
func (r reader) peek() jsontext.Kind { return r.dec.PeekKind() }

// at returns the position in the document after what was read last.
func (r reader) at() int { return int(r.dec.InputOffset()) }

// token reads the next token.
func (r reader) token() (jsontext.Token, error) {
	tok, err := r.dec.ReadToken()
	if err != nil || r.dec.StackDepth() > maxDepth {
		return jsontext.Token{}, ErrShape
	}
	return tok, nil
}

// value reads a whole value and returns where it is.
func (r reader) value() (Span, error) {
	v, err := r.dec.ReadValue()
	if err != nil || deeper(v, maxDepth-r.dec.StackDepth()) {
		return Span{}, ErrShape
	}
	return Span{r.at() - len(v), r.at()}, nil
}

// end checks that the document is over.
func (r reader) end() error {
	if _, err := r.dec.ReadToken(); err != io.EOF {
		return ErrShape
	}
	return nil
}

// deeper reports whether more than most objects and arrays are open at once in a value, which must be valid JSON.
func deeper(value []byte, most int) bool {
	if bytes.Count(value, []byte{'{'})+bytes.Count(value, []byte{'['}) <= most {
		return false
	}
	depth := 0
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '"':
			for i++; value[i] != '"'; i++ {
				if value[i] == '\\' {
					i++
				}
			}
		case '{', '[':
			if depth++; depth > most {
				return true
			}
		case '}', ']':
			depth--
		}
	}
	return false
}
