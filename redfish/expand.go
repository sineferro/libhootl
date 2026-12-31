// SPDX-License-Identifier: BSD-3-Clause

package redfish

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

// ErrExpandLimit means that an $expand would pass the limits that the caller gave.
var ErrExpandLimit = errors.New("redfish: the $expand is over its limit")

var errExpand = errors.New("redfish: not a kind of $expand")

// ExpandLimits limits one $expand: how many bodies it may ask for, and how many bytes the result may have.
type ExpandLimits struct{ Bodies, Bytes int }

// Lookup returns the body of a path, and false if there is none. level is 1 for a reference in the first body, 2 for one in a
// body that was put in at level 1, and so on. below says how many levels may still be expanded in the body that it returns.
// Do not change a returned body until Inline is done.
type Lookup func(path string, level int) (body []byte, below int, ok bool)

// Inline does an $expand. body must be one object. Inline returns it with references replaced by the bodies that get returns, and
// the references in those in turn. A reference is an object within a body that has only an @odata.id. All other bytes stay as
// they are, also those of the bodies put in.
//
// A reference stays as it is if get returns false or something that is not an object, or if its path has a query, a fragment, a
// host, or an empty, . or .. segment.
//
// The result is in parts. Write them one after the other.
func Inline(body []byte, e Expand, get Lookup, most ExpandLimits) ([][]byte, error) {
	if e.Kind != '.' && e.Kind != '~' && e.Kind != '*' {
		return nil, errExpand
	}
	if !jsondoc.IsObject(body) {
		return nil, jsondoc.ErrShape
	}
	if len(body) > most.Bytes {
		return nil, ErrExpandLimit
	}
	if e.Levels <= 0 {
		return [][]byte{body}, nil
	}
	in := &inliner{kind: e.Kind, get: get, most: most, checked: map[string][]byte{}}
	if err := in.walk(body, e.Levels, 1); err != nil {
		return nil, err
	}
	return in.out, nil
}

type inliner struct {
	kind    byte
	get     Lookup
	most    ExpandLimits
	asked   int
	out     [][]byte          // the output, in parts
	n       int               // how many bytes it has
	checked map[string][]byte // by path, the last body that was found to be an object
}

// chunk is the size of a part of the output. With parts, the output grows without being copied.
const chunk = 64 << 10

// put adds seg to the output, unless that would be too much.
func (in *inliner) put(seg []byte) error {
	if in.n+len(seg) > in.most.Bytes {
		return ErrExpandLimit
	}
	in.n += len(seg)
	for len(seg) > 0 {
		last := len(in.out) - 1
		if last < 0 || len(in.out[last]) == cap(in.out[last]) {
			in.out = append(in.out, make([]byte, 0, chunk))
			last++
		}
		k := min(len(seg), cap(in.out[last])-len(in.out[last]))
		in.out[last] = append(in.out[last], seg[:k]...)
		seg = seg[k:]
	}
	return nil
}

// walk adds body to the output, with its references replaced levels deep. hop is the level of the references in it.
func (in *inliner) walk(body []byte, levels, hop int) error {
	dec := jsontext.NewDecoder(bytes.NewReader(body))
	done := 0
	var visit func(inLinks bool) error
	visit = func(inLinks bool) error {
		switch dec.PeekKind() {
		case '{':
			return in.object(dec, body, &done, levels, hop, inLinks, visit)
		case '[':
			if _, err := dec.ReadToken(); err != nil {
				return jsondoc.ErrShape
			}
			for dec.PeekKind() != ']' {
				if err := visit(inLinks); err != nil {
					return err
				}
			}
		}
		if _, err := dec.ReadToken(); err != nil {
			return jsondoc.ErrShape
		}
		return nil
	}
	if err := visit(false); err != nil {
		return err
	}
	return in.put(body[done:])
}

func (in *inliner) object(dec *jsontext.Decoder, body []byte, done *int, levels, hop int, inLinks bool,
	visit func(bool) error) error {
	if _, err := dec.ReadToken(); err != nil {
		return jsondoc.ErrShape
	}
	start := int(dec.InputOffset()) - 1
	within := dec.StackDepth() > 1 // the outermost object is the body itself
	for first := true; dec.PeekKind() != '}'; first = false {
		tok, err := dec.ReadToken()
		if err != nil {
			return jsondoc.ErrShape
		}
		name := tok.String()
		if within && first && name == "@odata.id" && dec.PeekKind() == '"' {
			tok, _ = dec.ReadToken()
			target := tok.String()
			if dec.PeekKind() != '}' {
				continue
			}
			if _, err := dec.ReadToken(); err != nil {
				return jsondoc.ErrShape
			}
			return in.reference(body, done, start, int(dec.InputOffset()), target, levels, hop, inLinks)
		}
		if in.kind == '.' && name == "Links" {
			if err := dec.SkipValue(); err != nil {
				return jsondoc.ErrShape
			}
			continue
		}
		if err := visit(inLinks || name == "Links"); err != nil {
			return err
		}
	}
	if _, err := dec.ReadToken(); err != nil {
		return jsondoc.ErrShape
	}
	return nil
}

// reference replaces the reference at body[start:end] if the $expand is for it and there is a body for its target.
func (in *inliner) reference(body []byte, done *int, start, end int, target string, levels, hop int,
	inLinks bool) error {
	selected := in.kind == '*' || in.kind == '.' && !inLinks || in.kind == '~' && inLinks
	if !selected || !followed(target) {
		return nil
	}
	if in.asked >= in.most.Bodies {
		return ErrExpandLimit
	}
	in.asked++
	inner, below, ok := in.get(target, hop)
	if !ok {
		return nil
	}
	// A path is often asked for many times, and mostly has the same body each time. Comparing is much faster than checking.
	if good := in.checked[target]; good == nil || !bytes.Equal(inner, good) {
		if !jsondoc.IsObject(inner) {
			return nil
		}
		in.checked[target] = inner
	}
	if err := in.put(body[*done:start]); err != nil {
		return err
	}
	*done = end
	if levels <= 1 || below <= 0 {
		return in.put(inner)
	}
	return in.walk(inner, min(levels-1, below), hop+1)
}
