// SPDX-License-Identifier: BSD-3-Clause

package jsondoc

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"io"
)

var errDecode = errors.New("jsondoc: the document does not decode as asked")

// Decode reads a document into v as encoding/json does, but strictly: names match only in the same case, and a document with a
// Fault is an error. It ignores members that v has no field for. After an error, v may hold a part of the document.
func Decode(doc []byte, v any) error {
	r := open(doc)
	if json.UnmarshalDecode(r.dec, v) != nil || r.end() != nil || deeper(doc, maxDepth) {
		return errDecode
	}
	return nil
}

// Fault is a way in which a document is JSON for a tolerant reader only. The text of a Fault may be stored in files.
type Fault string

const (
	// DuplicateName means that an object holds a name twice.
	DuplicateName Fault = "duplicate-name"
	// InvalidText means that a string is not valid text: it holds bytes that are not UTF-8, or half a surrogate pair.
	InvalidText Fault = "invalid-text"
)

// FaultOf returns the fault of a document that has exactly one kind of fault. It returns false if the document has none, has
// both, is not JSON at all, or is over most bytes. It does not look at how deep the document is nested.
func FaultOf(doc []byte, most int) (Fault, bool) {
	if len(doc) > most || reads(doc) {
		return "", false
	}
	switch {
	case reads(doc, DuplicateName):
		return DuplicateName, true
	case reads(doc, InvalidText):
		return InvalidText, true
	}
	return "", false
}

// reads reports whether doc is one JSON value with no fault but those allowed, however deep. It holds none of it.
func reads(doc []byte, allowed ...Fault) bool {
	r := open(doc, allowed...)
	return r.dec.SkipValue() == nil && r.end() == nil
}

// maxNamesHeld is how many names the objects that are open at once may have in Faulty.
const maxNamesHeld = 1 << 16

// Faulty reports whether a document is JSON for a tolerant reader, such as encoding/json, but has a fault. It returns false for
// what is not JSON at all. It does not look at how deep the document is nested. It needs little memory whatever the document
// holds: if the objects that are open at once have more than 65536 names, it does not look further and returns true.
func Faulty(doc []byte) bool {
	// Most documents have no fault, and the decoder finds that out much faster. It has no limit on names itself, but each has a
	// colon, so a document with fewer colons than the limit cannot make it hold more.
	if bytes.Count(doc, []byte{':'}) < maxNamesHeld && reads(doc) || !jsonv1.Valid(doc) {
		return false
	}
	d := open(doc, DuplicateName).dec
	// One set holds the names of all open objects, each with its depth, and a stack holds the names of each. With a set for each
	// object, an emptied set would keep its memory, and a document could leave one at every depth.
	type named struct {
		depth int
		name  string
	}
	held := map[named]struct{}{}
	var open [][]string
	name := false
	for {
		tok, err := d.ReadToken()
		if err == io.EOF {
			return false
		}
		if err != nil {
			return true
		}
		switch k := tok.Kind(); {
		case name && k == '"':
			n := named{len(open), tok.String()}
			if _, twice := held[n]; twice || len(held) == maxNamesHeld {
				return true
			}
			held[n] = struct{}{}
			open[len(open)-1] = append(open[len(open)-1], n.name)
			name = false
			continue
		case k == '{' || k == '[':
			open = append(open, nil)
		case k == '}' || k == ']':
			for _, n := range open[len(open)-1] {
				delete(held, named{len(open), n})
			}
			open = open[:len(open)-1]
		}
		in, read := d.StackIndex(d.StackDepth())
		name = in == '{' && read%2 == 0
	}
}
