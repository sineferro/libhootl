// SPDX-License-Identifier: BSD-3-Clause

// Package jsondoc works on a JSON document whose shape is not known, and keeps its exact bytes. Use it to find, check, compare or
// cut out parts of a document that somebody else wrote. To read a document whose shape you know, take package jsonwalk.
//
// A place in a document is a JSON pointer (RFC 6901), such as /Members/0/Name. A Span says which bytes a value has there, so that
// a program can replace the value and leave all other bytes as they were.
//
// Broken documents are expected. No error quotes the document. All functions but Faulty and FaultOf refuse a document that is
// nested deeper than 64 objects and arrays. A document can also have a Fault, which some JSON readers accept and others do not:
//
//   - Decode, Get, Members, Elements, Locate, LocateAll, IsObject and VisitScalars refuse a document with a fault.
//   - ReadTree and VisitTrusted accept a name that comes twice in an object, but refuse text that is not valid UTF-8.
//   - Fields accepts both, and says how often a name came.
//
// Faulty and FaultOf tell whether a document has a fault, and which.
package jsondoc

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/sineferro/libhootl/files/bounded"
)

var (
	// ErrShape means that the input is not one JSON value of the kind that the function reads, or is nested too deep.
	ErrShape = errors.New("jsondoc: not the JSON value asked for")
	// ErrBound means that the document holds more than the limit that the caller gave, or has a pointer that is too long. It
	// wraps bounded.ErrTooLong.
	ErrBound = fmt.Errorf("jsondoc: over a bound: %w", bounded.ErrTooLong)
	// ErrAbsent means that the document has no value at the pointer.
	ErrAbsent = errors.New("jsondoc: the document has no value at the pointer")
)

// Span is a range of bytes of a document: doc[s.Start:s.End].
type Span struct{ Start, End int }

// Member is one member of an object. The Key span includes the quotes.
type Member struct {
	Name       string
	Key, Value Span
}

// Members returns the members of an object, in order, but not those of the objects in it. The document must be one object.
func Members(object []byte) ([]Member, error) {
	r := open(object)
	if tok, err := r.token(); err != nil || tok.Kind() != '{' {
		return nil, ErrShape
	}
	var out []Member
	for r.peek() != '}' {
		before := r.at()
		tok, err := r.token()
		if err != nil {
			return nil, err
		}
		name, keyEnd := tok.String(), r.at()
		value, err := r.value()
		if err != nil {
			return nil, err
		}
		keyStart := before + bytes.IndexByte(object[before:keyEnd], '"')
		out = append(out, Member{Name: name, Key: Span{keyStart, keyEnd}, Value: value})
	}
	if _, err := r.token(); err != nil {
		return nil, err
	}
	if err := r.end(); err != nil {
		return nil, err
	}
	return out, nil
}

// Index returns the position of the first member with this name, or -1.
func Index(members []Member, name string) int {
	for i, m := range members {
		if m.Name == name {
			return i
		}
	}
	return -1
}

// Elements returns where the elements of an array are, in order. The document must be one array.
func Elements(array []byte) ([]Span, error) {
	r := open(array)
	if tok, err := r.token(); err != nil || tok.Kind() != '[' {
		return nil, ErrShape
	}
	var out []Span
	for r.peek() != ']' {
		value, err := r.value()
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	if _, err := r.token(); err != nil {
		return nil, err
	}
	if err := r.end(); err != nil {
		return nil, err
	}
	return out, nil
}

// IsObject reports whether Members can read doc.
func IsObject(doc []byte) bool {
	r := open(doc)
	if r.peek() != '{' {
		return false
	}
	_, err := r.value()
	return err == nil && r.end() == nil
}
