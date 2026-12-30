// SPDX-License-Identifier: BSD-3-Clause

package yamlfile

import (
	"io"
	"reflect"

	"go.yaml.in/yaml/v3"
)

// Decoder sets how the values of a file get into a struct. The zero value uses the tags "yaml" and the decoder of
// go.yaml.in/yaml. Set the fields for a file that another program reads too, with a decoder of its own, so that both understand
// it alike.
type Decoder struct {
	// Tag is the key of the struct tags that name the fields: "json", or "" for "yaml". With "json", a field has the name that
	// encoding/json gives it, also in an embedded struct. The file has to write that name in the same letters, although
	// encoding/json would take kind for Kind.
	Tag string
	// Decode reads a document into v. The form of the document has been checked before. If the error is a *yaml.TypeError, Read
	// looks for the value that is wrong and describes it. The text of any other error is kept. Nil means root.Decode.
	Decode func(text []byte, root *yaml.Node, v any) error
	// AsItIs reports whether a type takes any value without decoding it, such as json.RawMessage. Nil means that none does, but
	// for interfaces and yaml.Node.
	AsItIs func(t reflect.Type) bool
	// Rewrites reports whether Decode changes a value that is written without quotes when it reads it as a text, as when it makes
	// 31 of 0x1f. Read refuses such a value and asks for quotes. Nil means that Decode changes none.
	Rewrites func(n *yaml.Node) bool
}

// Read calls the Read of the zero Decoder.
func Read(r io.Reader, most int, head Head, form error, v any) error {
	return Decoder{}.Read(r, most, head, form, v)
}

// ReadFile calls the ReadFile of the zero Decoder.
func ReadFile(path string, most int, head Head, form error, v any) error {
	return Decoder{}.ReadFile(path, most, head, form, v)
}

func (d Decoder) decode(text []byte, root *yaml.Node, v any) error {
	if d.Decode == nil {
		return root.Decode(v)
	}
	return d.Decode(text, root, v)
}

func (d Decoder) asItIs(t reflect.Type) bool { return d.AsItIs != nil && d.AsItIs(t) }
func (d Decoder) rewrites(n *yaml.Node) bool { return d.Rewrites != nil && d.Rewrites(n) }
