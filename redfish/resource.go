// SPDX-License-Identifier: BSD-3-Clause

package redfish

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

// Kind says what a link is for. The text of a Kind may be stored in files.
type Kind string

const (
	// ToResource is a link to another resource, which a client may GET.
	ToResource Kind = ""
	// ToAction is the target of an action, for a POST.
	ToAction Kind = "action"
	// ToEvents is a stream of server-sent events, which does not end.
	ToEvents Kind = "sse"
	// ToUpload is where a client pushes firmware.
	ToUpload Kind = "upload"
	// ToAttachment is additional data of a log entry, often a large file.
	ToAttachment Kind = "attachment"
	// ToImage is the image of virtual media.
	ToImage Kind = "image"
	// ToOther is any other property whose name ends in Uri or Url.
	ToOther Kind = "uri"
)

// Link is a link in a body: the JSON pointer to it, the text exactly as the service wrote it, and what it is for.
type Link struct {
	Pointer, Raw string
	Kind         Kind
}

// Resource is what a client that walks a service needs from a body. If a property comes twice, the last one counts.
type Resource struct {
	// Links are the links, in order. If Cut is true, the body has more links than the limits allow, and the rest is missing here.
	Links []Link
	Cut   bool
	// ODataType is the text of the @odata.type, or "" if there is none. ResourceType returns the short name in it.
	ODataType string
	// Count is the Members@odata.count, or nil if there is none.
	Count *int
	// Members is how many elements the Members array has. EmptyMembers says that there is such an array, with none.
	Members      int
	EmptyMembers bool
}

// The bounds that keep a broken body from deciding how much memory its reader needs.
const (
	maxDepth   = 64
	maxPointer = 1 << 10
)

// ReadResource reads a body. It returns at most most links, and their pointers and texts together have at most room bytes. If the
// body has more, ReadResource returns the first links and sets Cut. That is not an error, so check Cut if you need all links.
//
// It is an error if the body is not one JSON value, if it is nested deeper than 64 levels, or if the pointer to a link is over
// 1 KiB. A name that comes twice is no error, as in encoding/json.
func ReadResource(body []byte, most int, room int64) (Resource, error) {
	w := walker{dec: json.NewDecoder(bytes.NewReader(body)), most: most, room: room}
	w.dec.UseNumber()
	if _, _, err := w.value(false, false); err != nil {
		return Resource{}, jsondoc.ErrShape
	}
	if _, err := w.dec.Token(); err != io.EOF {
		return Resource{}, jsondoc.ErrShape
	}
	return w.res, nil
}

// Links returns all links of a body. Use it only for a body whose size is limited.
func Links(body []byte) ([]Link, error) {
	res, err := ReadResource(body, math.MaxInt, math.MaxInt64)
	return res.Links, err
}

type walker struct {
	dec   *json.Decoder
	path  []string // to the value that is read now
	depth int      // how many objects and arrays that value is in
	most  int
	room  int64 // what is left of it
	res   Resource
}

// value reads one value. It returns its token, which for an object or array is the opening one, and the length of an array. A
// registry entry is an object in the outermost Location array.
func (w *walker) value(inActions, registryEntry bool) (json.Token, int, error) {
	tok, err := w.dec.Token()
	if err != nil {
		return nil, 0, err
	}
	if tok == json.Delim('{') || tok == json.Delim('[') {
		if w.depth++; w.depth > maxDepth {
			return nil, 0, jsondoc.ErrShape
		}
		defer func() { w.depth-- }()
	}
	switch tok {
	case json.Delim('{'):
		return tok, 0, w.object(inActions, registryEntry)
	case json.Delim('['):
		n, err := w.array(inActions)
		return tok, n, err
	}
	return tok, 0, nil
}

func (w *walker) object(inActions, registryEntry bool) error {
	top := len(w.path) == 0
	for w.dec.More() {
		tok, err := w.dec.Token()
		if err != nil {
			return err
		}
		key := tok.(string)
		w.path = append(w.path, key)
		v, n, err := w.value(inActions || key == "Actions", false)
		if err != nil {
			return err
		}
		if kind, ok := kindOf(key, inActions, registryEntry); ok {
			if s, isString := v.(string); isString {
				if err := w.keep(s, kind); err != nil {
					return err
				}
			}
		}
		if top {
			w.outermost(key, v, n)
		}
		w.path = w.path[:len(w.path)-1]
	}
	_, err := w.dec.Token()
	return err
}

// keep adds the link raw at the current path. If there is no room for it, it and all later links are cut.
func (w *walker) keep(raw string, kind Kind) error {
	n := pointerLen(w.path)
	if n > maxPointer {
		return jsondoc.ErrShape
	}
	size := int64(n + len(raw))
	if w.res.Cut = w.res.Cut || len(w.res.Links) >= w.most || size > w.room; w.res.Cut {
		return nil
	}
	w.res.Links = append(w.res.Links, Link{Pointer: jsondoc.Pointer(w.path...), Raw: raw, Kind: kind})
	w.room -= size
	return nil
}

// outermost notes a member of the outermost object. v is its token, and n its length if it is an array.
func (w *walker) outermost(key string, v json.Token, n int) {
	switch key {
	case "@odata.type":
		w.res.ODataType, _ = v.(string)
	case "Members@odata.count":
		w.res.Count = nil
		if num, ok := v.(json.Number); ok {
			if c, err := strconv.Atoi(string(num)); err == nil {
				w.res.Count = &c
			}
		}
	case "Members":
		w.res.Members, w.res.EmptyMembers = n, v == json.Delim('[') && n == 0
	}
}

func (w *walker) array(inActions bool) (int, error) {
	registry := len(w.path) == 1 && w.path[0] == "Location"
	i := 0
	for ; w.dec.More(); i++ {
		w.path = append(w.path, strconv.Itoa(i))
		if _, _, err := w.value(inActions, registry); err != nil {
			return 0, err
		}
		w.path = w.path[:len(w.path)-1]
	}
	_, err := w.dec.Token()
	return i, err
}

// kindOf says whether a string with this name is a link, and of which kind.
func kindOf(name string, inActions, registryEntry bool) (kind Kind, link bool) {
	switch name {
	case "@odata.id", "Members@odata.nextLink", "@odata.nextLink", "@Redfish.ActionInfo":
		return ToResource, true
	case "target":
		return ToAction, inActions
	case "Uri":
		if registryEntry {
			return ToResource, true
		}
	case "ServerSentEventUri":
		return ToEvents, true
	case "HttpPushUri", "MultipartHttpPushUri":
		return ToUpload, true
	case "AdditionalDataURI":
		return ToAttachment, true
	case "Image":
		return ToImage, true
	}
	for _, suffix := range []string{"Uri", "URI", "Url", "URL"} {
		if strings.HasSuffix(name, suffix) {
			return ToOther, true
		}
	}
	return "", false
}

// IsMember reports whether the pointer of a link is that of a member of a collection: /Members/0/@odata.id, or another number.
func IsMember(pointer string) bool {
	n, ok := strings.CutPrefix(pointer, "/Members/")
	n, ok2 := strings.CutSuffix(n, "/@odata.id")
	_, err := strconv.ParseUint(n, 10, 64)
	return ok && ok2 && err == nil
}

// pointerLen returns how long the pointer for path is, without making it.
func pointerLen(path []string) int {
	n := 0
	for _, p := range path {
		n += 1 + len(p) + strings.Count(p, "~") + strings.Count(p, "/")
	}
	return n
}
