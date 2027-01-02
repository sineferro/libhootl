// SPDX-License-Identifier: BSD-3-Clause

package redfishtest

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/encoding/jsondoc"
	"github.com/sineferro/libhootl/redfish"
	"github.com/sineferro/libhootl/redfish/dmtf"
)

// Unknown returns the JSON pointers to the properties of a resource that its schema does not have, in order, and nil if there
// are none. A test of a service calls it for each body that the service serves. The schema is that of the @odata.type, also of a
// resource that is put into another. A body without a type that DMTF has is unknown at /@odata.type.
//
// What DMTF does not say, as for what is in an array or a read-only object, is checked by name only: some schema has to have a
// property of this name. What is under Oem is not checked.
func Unknown(body []byte) []string {
	var v map[string]any
	if json.Unmarshal(body, &v) != nil {
		return []string{""}
	}
	var out []string
	resource(v, "", &out)
	return out
}

// collection has the properties of every resource collection, whose schemas are in no version that dmtf lists.
var collection = []string{"@odata.context", "@odata.etag", "@odata.id", "@odata.type", "Description", "Members",
	"Members@odata.count", "Members@odata.nextLink", "Name", "Oem"}

// resource checks an object that has an @odata.type of its own.
func resource(v map[string]any, at string, out *[]string) {
	typ, _ := v["@odata.type"].(string)
	name := redfish.ResourceType(typ)
	if base, ok := strings.CutSuffix(name, "Collection"); ok {
		if _, known := dmtf.ReadOnly("#"+base+".v1_0_0."+base, "/@odata.id"); !known {
			*out = append(*out, at+"/@odata.type")
			return
		}
		for _, n := range slices.Sorted(maps.Keys(v)) {
			if !slices.Contains(collection, n) && !strings.HasPrefix(n, "@Redfish.") {
				*out = append(*out, at+jsondoc.Pointer(n))
			} else {
				inner(v[n], at+jsondoc.Pointer(n), out)
			}
		}
		return
	}
	// A message in a list of messages has no schema in the data, as it is no resource.
	if name == "Message" {
		return
	}
	if _, known := dmtf.ReadOnly(typ, "/@odata.type"); !known {
		*out = append(*out, at+"/@odata.type")
		return
	}
	object(v, typ, at, "", out)
}

// object checks the members of an object that is at pointer in a resource of the type typ, and at the pointer at in the body.
func object(v map[string]any, typ, at, pointer string, out *[]string) {
	for _, n := range slices.Sorted(maps.Keys(v)) {
		if n == "Oem" {
			continue
		}
		here, schema := at+jsondoc.Pointer(n), pointer+jsondoc.Pointer(n)
		base, annotation, annotated := strings.Cut(n, "@")
		if annotated && base != "" && (strings.HasPrefix(annotation, "Redfish.") || strings.HasPrefix(annotation, "Message.")) {
			n, schema = base, pointer+jsondoc.Pointer(base)
		}
		if !strings.HasPrefix(n, "@") && !dmtf.Properties().Has(n) {
			*out = append(*out, here)
			continue
		}
		// What an action says of a parameter is not in the schema, which has only the target and the title.
		said := strings.HasPrefix(n, "@Redfish.") || strings.HasPrefix(n, "@Message.") ||
			annotated && strings.HasPrefix(pointer, "/Actions/")
		if _, known := dmtf.ReadOnly(typ, schema); !known && !said {
			*out = append(*out, here)
			continue
		}
		if annotated {
			continue
		}
		switch child := v[n].(type) {
		case map[string]any:
			if _, own := child["@odata.type"]; own {
				resource(child, here, out)
			} else {
				object(child, typ, here, schema, out)
			}
		case []any:
			inner(child, here, out)
		}
	}
}

// inner checks what is in a value that no pointer of a schema reaches.
func inner(v any, at string, out *[]string) {
	switch v := v.(type) {
	case map[string]any:
		if _, own := v["@odata.type"]; own {
			resource(v, at, out)
			return
		}
		for _, n := range slices.Sorted(maps.Keys(v)) {
			switch {
			case n == "Oem":
			case !strings.HasPrefix(n, "@") && !dmtf.Properties().Has(n):
				*out = append(*out, at+jsondoc.Pointer(n))
			default:
				inner(v[n], at+jsondoc.Pointer(n), out)
			}
		}
	case []any:
		for i, e := range v {
			inner(e, at+"/"+strconv.Itoa(i), out)
		}
	}
}
