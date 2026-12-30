// SPDX-License-Identifier: BSD-3-Clause

package jsondoc

import (
	"bytes"
	"encoding/json/jsontext"
	"strconv"
)

// maxPointer is the longest pointer that VisitScalars reads.
const maxPointer = 1 << 10

// VisitScalars calls visit for every string, number, true, false and null in a document, in order. visit gets the pointer to the
// value, its kind ('"', '0', 't', 'f' or 'n'), and where it is. The pointer is valid only until visit returns.
//
// It returns ErrBound if there are more than most values, or if a pointer is over 1 KiB, and ErrShape if the document is not one
// JSON value. If visit returns an error, it stops with that error.
func VisitScalars(doc []byte, most int, visit func(pointer []byte, kind byte, at Span) error) error {
	return visitScalars(open(doc), most, visit)
}

// VisitTrusted is VisitScalars without the check for names that come twice, and faster. Use it only for a document that is known
// to have none, or was made from such a one.
func VisitTrusted(doc []byte, most int, visit func(pointer []byte, kind byte, at Span) error) error {
	return visitScalars(open(doc, DuplicateName), most, visit)
}

func visitScalars(r reader, most int, visit func(pointer []byte, kind byte, at Span) error) error {
	var ptr, seg []byte // the pointer of the innermost open container, and the token of the next value in it
	var opened []int    // for each open container, how long the pointer was before it
	count := 0
	for started := false; ; started = true {
		depth := r.dec.StackDepth()
		if started && depth == 0 {
			return r.end()
		}
		k := r.peek()
		if k == '}' || k == ']' {
			if _, err := r.token(); err != nil {
				return ErrShape
			}
			ptr, opened = ptr[:opened[len(opened)-1]], opened[:len(opened)-1]
			continue
		}
		seg = seg[:0]
		if depth > 0 {
			switch kind, n := r.dec.StackIndex(depth); kind {
			case '{':
				name, err := r.dec.ReadValue()
				if err != nil {
					return ErrShape
				}
				if seg, err = escaped(seg, name); err != nil {
					return ErrShape
				}
				k = r.peek()
			case '[':
				seg = strconv.AppendInt(seg, n, 10)
			}
		}
		if k == 0 || k == '}' || k == ']' {
			return ErrShape
		}
		at := len(ptr)
		if depth > 0 {
			if ptr = append(append(ptr, '/'), seg...); len(ptr) > maxPointer {
				return ErrBound
			}
		}
		if k == '{' || k == '[' {
			if _, err := r.token(); err != nil {
				return ErrShape
			}
			opened = append(opened, at)
			continue
		}
		value, err := r.value()
		if err != nil {
			return ErrShape
		}
		if count++; count > most {
			return ErrBound
		}
		if err := visit(ptr, byte(k), value); err != nil {
			return err
		}
		ptr = ptr[:at]
	}
}

// escaped appends a name, given as a quoted JSON string, to seg as it stands in a pointer.
func escaped(seg, name []byte) ([]byte, error) {
	start := len(seg)
	seg, err := jsontext.AppendUnquote(seg, name)
	if err != nil {
		return seg, err
	}
	if bytes.IndexByte(seg[start:], '~') >= 0 || bytes.IndexByte(seg[start:], '/') >= 0 {
		raw := string(seg[start:])
		seg = seg[:start]
		for i := range len(raw) {
			switch raw[i] {
			case '~':
				seg = append(seg, "~0"...)
			case '/':
				seg = append(seg, "~1"...)
			default:
				seg = append(seg, raw[i])
			}
		}
	}
	return seg, nil
}
