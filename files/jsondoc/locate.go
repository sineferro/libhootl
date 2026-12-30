// SPDX-License-Identifier: BSD-3-Clause

package jsondoc

import (
	"encoding/json/jsontext"
	"strconv"
	"strings"
)

// Locate returns where the value at a pointer is. The document must be one object, and the pointer must lead to a value in it,
// not to the document itself. If there is no such value, or this is not a pointer, the error is ErrAbsent.
func Locate(doc []byte, pointer string) (Span, error) {
	spans, found, err := LocateAll(doc, []string{pointer})
	switch {
	case err != nil:
		return Span{}, err
	case !found[0]:
		return Span{}, ErrAbsent
	}
	return spans[0], nil
}

// Get decodes the value at a pointer into v. It finds the value as Locate does and decodes it as Decode does, with the errors of
// both. So the error is ErrAbsent only if there is no value.
func Get(doc []byte, pointer string, v any) error {
	at, err := Locate(doc, pointer)
	if err != nil {
		return err
	}
	return Decode(doc[at.Start:at.End], v)
}

// LocateAll does what Locate does for many pointers, and reads the document only once. found[i] says whether there is a value at
// pointers[i], and spans[i] where it is. The error is only for a document that is not one object.
func LocateAll(doc []byte, pointers []string) (spans []Span, found []bool, err error) {
	s := seeker{r: open(doc), want: map[string][]int{}, below: map[string]bool{},
		spans: make([]Span, len(pointers)), found: make([]bool, len(pointers))}
	for i, p := range pointers {
		tokens, ok := Tokens(p)
		if !ok || len(tokens) == 0 {
			continue
		}
		s.want[p] = append(s.want[p], i)
		for p != "" {
			p = p[:strings.LastIndexByte(p, '/')]
			s.below[p] = true
		}
	}
	if s.r.peek() != '{' || s.value("") != nil || s.r.end() != nil {
		return nil, nil, ErrShape
	}
	return s.spans, s.found, nil
}

// seeker goes only into the objects and arrays that hold a value it wants.
type seeker struct {
	r     reader
	want  map[string][]int // by pointer, the places of the results
	below map[string]bool  // the pointers that lead towards one in want
	spans []Span
	found []bool
}

func (s *seeker) value(at string) error {
	if k := s.r.peek(); s.below[at] && (k == '{' || k == '[') {
		if _, err := s.r.token(); err != nil {
			return err
		}
		start := s.r.at() - 1
		if err := s.within(at, k); err != nil {
			return err
		}
		s.take(at, Span{start, s.r.at()})
		return nil
	}
	v, err := s.r.value()
	if err == nil {
		s.take(at, v)
	}
	return err
}

// within reads an object or array after its opening token, up to and with the closing one.
func (s *seeker) within(at string, kind jsontext.Kind) error {
	if kind == '{' {
		for s.r.peek() != '}' {
			name, err := s.r.token()
			if err != nil {
				return err
			}
			if err := s.value(at + "/" + Escape(name.String())); err != nil {
				return err
			}
		}
	} else {
		for i := 0; s.r.peek() != ']'; i++ {
			if err := s.value(at + "/" + strconv.Itoa(i)); err != nil {
				return err
			}
		}
	}
	_, err := s.r.token()
	return err
}

func (s *seeker) take(at string, v Span) {
	for _, i := range s.want[at] {
		s.spans[i], s.found[i] = v, true
	}
}
