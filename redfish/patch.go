// SPDX-License-Identifier: BSD-3-Clause

package redfish

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

// Property is a property that a request sets: the JSON pointer to it, and its value exactly as the client wrote it. The value is
// never an object, because each member of an object is a property of its own, but it may be an array or {}.
type Property struct {
	Pointer string
	Value   json.RawMessage
}

const (
	maxPatchDepth = 8
	maxProperties = 4096
)

// ReadPatch returns the properties that the body of a PATCH or POST sets, in order. An empty body sets none.
//
// It returns false if the body is not one JSON object, or is one that a service should not accept: it has a jsondoc.Fault, a name
// holds a control character or one that changes the direction of text, objects and arrays are nested deeper than 8 levels, there
// are more than 4096 properties, a JSON pointer in the body is over 1 KiB, or a number is beyond the range of a float64, as many
// clients could not read the resource then. The caller limits the size of the body.
func ReadPatch(body []byte) ([]Property, bool) {
	if len(body) == 0 {
		return nil, true
	}
	// This also checks the length of the pointers, those into arrays too, by the limit that all of jsondoc has.
	if jsondoc.VisitScalars(body, len(body), func(_ []byte, kind byte, at jsondoc.Span) error {
		if kind != '0' {
			return nil
		}
		_, err := strconv.ParseFloat(string(body[at.Start:at.End]), 64)
		return err
	}) != nil {
		return nil, false
	}
	var p patchReader
	members, err := jsondoc.Members(body)
	if err != nil || !p.members(body, members, "", 1) {
		return nil, false
	}
	return p.out, true
}

// Patchable reports whether ReadPatch accepts a body in which a property has this value.
func Patchable(value []byte) bool {
	if !json.Valid(value) {
		return false
	}
	_, ok := ReadPatch(slices.Concat([]byte(`{"v":`), value, []byte(`}`)))
	return ok
}

type patchReader struct{ out []Property }

// members adds the properties in an object. prefix is the pointer to the object, and depth how many objects are open in it.
func (p *patchReader) members(object []byte, members []jsondoc.Member, prefix string, depth int) bool {
	for _, m := range members {
		pointer, value := prefix+jsondoc.Pointer(m.Name), object[m.Value.Start:m.Value.End]
		if !allowed(m.Name) {
			return false
		}
		if value[0] == '{' {
			inner, err := jsondoc.Members(value)
			if err != nil || depth == maxPatchDepth {
				return false
			}
			if len(inner) > 0 {
				if !p.members(value, inner, pointer, depth+1) {
					return false
				}
				continue
			}
		}
		if !fits(value, depth) || len(p.out) == maxProperties {
			return false
		}
		p.out = append(p.out, Property{Pointer: pointer, Value: value})
	}
	return true
}

// fits reports whether a value that is in depth objects and arrays is not nested too deep, and has only names that are allowed.
func fits(value []byte, depth int) bool {
	if value[0] != '[' && value[0] != '{' {
		return true
	}
	if depth == maxPatchDepth {
		return false
	}
	members, err := jsondoc.Members(value)
	if value[0] == '[' {
		var elements []jsondoc.Span
		elements, err = jsondoc.Elements(value)
		for _, e := range elements {
			members = append(members, jsondoc.Member{Value: e})
		}
	}
	return err == nil && !slices.ContainsFunc(members, func(m jsondoc.Member) bool {
		return !allowed(m.Name) || !fits(value[m.Value.Start:m.Value.End], depth+1)
	})
}

// allowed reports whether the name of a property has no control character and none that changes the direction of text.
func allowed(name string) bool {
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r < 0x20 || r >= 0x7f && r <= 0x9f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
	})
}
