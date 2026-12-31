// SPDX-License-Identifier: BSD-3-Clause

// Package jsonwalk reads a JSON document of a known shape, one value at a time, and limits the size of each value. Use it for
// JSON from a device or a file that may be broken, instead of decoding everything into a struct. If you do not know the shape, or
// need the exact bytes of some values, take package jsondoc.
//
// Make a Walk with New, and call the method for the value that must come next: Object, Elements, Text, Int and so on. Call End
// after the last. A value of another type is an ErrShape, and one over its limit is an ErrBound. Neither error quotes the input.
// After an error, do not go on with the same Walk.
//
// The limits count bytes as they are in the input, so a string includes its quotes and escapes.
//
// Object and ObjectWith refuse a name that comes twice. Members and Raw do not.
package jsonwalk

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/sineferro/libhootl/files/bounded"
)

var (
	// ErrBound means that a value is larger than the limit that the caller gave. It wraps bounded.ErrTooLong.
	ErrBound = fmt.Errorf("jsonwalk: over a bound: %w", bounded.ErrTooLong)
	// ErrShape means that the input is not JSON, or that the next value is not what the caller asked for.
	ErrShape = errors.New("jsonwalk: not the shape asked for")
)

// Walk reads one document from start to end. It is not safe for concurrent use.
type Walk struct {
	d *jsontext.Decoder
	b []byte
}

// New returns a reader of b. It does not copy b, so do not change b while the Walk or a value from Raw is in use.
func New(b []byte) *Walk {
	return &Walk{d: jsontext.NewDecoder(bytes.NewBuffer(b), jsontext.AllowDuplicateNames(true)), b: b}
}

// Kind returns the kind of the next value without reading it, such as '{' or '"'. It returns 0 if there is none, or if it is not
// JSON.
func (w *Walk) Kind() jsontext.Kind { return w.d.PeekKind() }

// Object reads an object that has exactly the names in fields, in any order. For each name it calls the function, which must read
// the value.
func (w *Walk) Object(fields map[string]func() error) error { return w.ObjectWith(fields, nil) }

// ObjectWith reads an object as Object does, but the names in optional may be missing.
func (w *Walk) ObjectWith(fields, optional map[string]func() error) error {
	most := 2
	for name := range fields {
		most = max(most, 6*len(name)+2)
	}
	for name := range optional {
		most = max(most, 6*len(name)+2)
	}
	seen := make(map[string]bool, len(fields))
	required := 0
	err := w.Members(most, func(name string) error {
		f, ok := fields[name]
		if ok {
			required++
		} else {
			f, ok = optional[name]
		}
		if !ok || seen[name] {
			return ErrShape
		}
		seen[name] = true
		return f()
	})
	if err == nil && required != len(fields) {
		return ErrShape
	}
	return err
}

// Members reads an object with any names, each of at most most bytes. It calls each for every name, and each must read the value.
// Members does not notice if a name comes twice.
func (w *Walk) Members(most int, each func(name string) error) error {
	if tok, err := w.d.ReadToken(); err != nil || tok.Kind() != '{' {
		return ErrShape
	}
	for w.d.PeekKind() != '}' {
		name, err := w.Text(most)
		if err != nil {
			return err
		}
		if err := each(name); err != nil {
			return err
		}
	}
	_, err := w.d.ReadToken()
	return shape(err)
}

// Elements reads a list of at most most elements. It calls each for every element, and each must read it.
func (w *Walk) Elements(most int, each func() error) error {
	if tok, err := w.d.ReadToken(); err != nil || tok.Kind() != '[' {
		return ErrShape
	}
	for n := 0; w.d.PeekKind() != ']'; n++ {
		switch {
		case n == most:
			return ErrBound
		case w.d.PeekKind() == 0:
			return ErrShape
		}
		if err := each(); err != nil {
			return err
		}
	}
	_, err := w.d.ReadToken()
	return shape(err)
}

// Raw reads any value of at most most bytes. It returns the value as it is in the input, and shares its memory. Use it also to
// skip a value.
func (w *Walk) Raw(most int) ([]byte, error) {
	if k := w.d.PeekKind(); k != '{' && k != '[' {
		v, err := w.d.ReadValue()
		switch {
		case err != nil:
			return nil, ErrShape
		case len(v) > most:
			return nil, ErrBound
		}
		end := int(w.d.InputOffset())
		return w.b[end-len(v) : end], nil
	}
	if _, err := w.d.ReadToken(); err != nil {
		return nil, ErrShape
	}
	start := int(w.d.InputOffset()) - 1
	for depth := 1; depth > 0; {
		tok, err := w.d.ReadToken()
		switch {
		case err != nil:
			return nil, ErrShape
		case int(w.d.InputOffset())-start > most:
			return nil, ErrBound
		}
		switch tok.Kind() {
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
	}
	return w.b[start:w.d.InputOffset()], nil
}

// Text reads a string of at most most bytes, including the quotes, and returns it decoded.
func (w *Walk) Text(most int) (string, error) {
	if w.d.PeekKind() != '"' {
		return "", ErrShape
	}
	v, err := w.Raw(most)
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(v, '\\') < 0 {
		return string(v[1 : len(v)-1]), nil
	}
	s, err := jsontext.AppendUnquote(nil, v)
	if err != nil {
		return "", ErrShape
	}
	return string(s), nil
}

// Number reads a number of at most most bytes, and returns its digits as they are in the input.
func (w *Walk) Number(most int) (string, error) {
	if w.d.PeekKind() != '0' {
		return "", ErrShape
	}
	v, err := w.Raw(most)
	return string(v), err
}

// Int reads an integer of at most most bytes. A number that does not fit an int is an ErrShape.
func (w *Walk) Int(most int) (int, error) {
	s, err := w.Number(most)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(s)
	return n, shape(err)
}

// Instant reads a string with a time in the form of RFC 3339.
func (w *Walk) Instant() (time.Time, error) {
	s, err := w.Text(64)
	if err != nil {
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, ErrShape
	}
	return t, nil
}

// Bool reads true or false.
func (w *Walk) Bool() (bool, error) {
	if k := w.d.PeekKind(); k != 't' && k != 'f' {
		return false, ErrShape
	}
	tok, err := w.d.ReadToken()
	if err != nil {
		return false, ErrShape
	}
	return tok.Bool(), nil
}

// End returns nil if the document has ended, and ErrShape if anything but white space follows.
func (w *Walk) End() error {
	if _, err := w.d.ReadToken(); err != io.EOF {
		return ErrShape
	}
	return nil
}

func shape(err error) error {
	if err != nil {
		return ErrShape
	}
	return nil
}
