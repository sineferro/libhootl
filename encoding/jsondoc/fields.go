// SPDX-License-Identifier: BSD-3-Clause

package jsondoc

import (
	"encoding/json/jsontext"
	"strconv"
	"strings"
)

// Field is what a document holds at a pointer. Count says how often the member came. If the last one was a string, IsText is true
// and Text is the string.
type Field struct {
	Count  int
	Text   string
	IsText bool
}

// Fields returns what the document holds at each of the pointers. A pointer that leads to nothing is not in the result. It finds
// the members of an object that is in an array, but not the elements of an array themselves.
//
// Fields accepts a document with a Fault. If a name comes twice, Count is 2. Bytes that are not valid text become U+FFFD.
func Fields(doc []byte, pointers ...string) (map[string]Field, error) {
	f := fields{r: open(doc, DuplicateName, InvalidText), want: map[string]bool{}, out: map[string]Field{}}
	for _, p := range pointers {
		f.want[p] = true
		f.deepest = max(f.deepest, strings.Count(p, "/"))
	}
	if _, err := f.value(); err != nil || f.r.end() != nil {
		return nil, ErrShape
	}
	return f.out, nil
}

type fields struct {
	r       reader
	want    map[string]bool
	deepest int // no pointer in want has more tokens
	path    []string
	out     map[string]Field
}

// value reads a value, and returns its token if it is not an object or array.
func (f *fields) value() (jsontext.Token, error) {
	tok, err := f.r.token()
	if err != nil {
		return tok, err
	}
	switch tok.Kind() {
	case '{':
		return tok, f.object()
	case '[':
		return tok, f.array()
	}
	return tok, nil
}

func (f *fields) object() error {
	for f.r.peek() != '}' {
		tok, err := f.r.token()
		if err != nil {
			return err
		}
		f.path = append(f.path, tok.String())
		if err := f.member(); err != nil {
			return err
		}
		f.path = f.path[:len(f.path)-1]
	}
	_, err := f.r.token()
	return err
}

// member reads the value at the current path.
func (f *fields) member() error {
	pointer := ""
	if len(f.path) <= f.deepest {
		pointer = Pointer(f.path...)
	}
	v, err := f.value()
	if err != nil || !f.want[pointer] || pointer == "" {
		return err
	}
	field := Field{Count: f.out[pointer].Count + 1}
	if field.IsText = v.Kind() == '"'; field.IsText {
		field.Text = v.String()
	}
	f.out[pointer] = field
	return nil
}

func (f *fields) array() error {
	for i := 0; f.r.peek() != ']'; i++ {
		name := ""
		if len(f.path) < f.deepest {
			name = strconv.Itoa(i)
		}
		f.path = append(f.path, name)
		if _, err := f.value(); err != nil {
			return err
		}
		f.path = f.path[:len(f.path)-1]
	}
	_, err := f.r.token()
	return err
}
