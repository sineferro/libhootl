// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"encoding/hex"
	"fmt"

	"github.com/sineferro/libhootl/tools/internal/scan"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

const (
	maxStore     = 16 << 20 // the bytes of a store of variables
	maxStores    = 256
	maxVariables = 1 << 16 // in a store
)

// store is a place where the firmware keeps variables. What it changes it writes anew, so old values stay there for a while.
type store struct {
	At        *int64     `json:"at,omitempty"`
	Size      int64      `json:"size"`
	Form      string     `json:"form"`
	Notes     []string   `json:"notes,omitempty"`
	Variables []variable `json:"variables"`
}

type variable struct {
	Name       string `json:"name"`
	GUID       *guid  `json:"guid,omitempty"` // not there if the store does not have it
	Attributes uint32 `json:"attributes"`
	Deleted    bool   `json:"deleted,omitempty"` // or replaced
	Value      string `json:"value"`             // in hexadecimal digits
	size       int
}

const (
	formPlain  = "UEFI"
	formSigned = "UEFI, authenticated"
	formNVAR   = "NVAR"
)

var (
	plainStore  = mustGUID("ddcf3616-3275-4164-98b6-fe85707ffe7d")
	signedStore = mustGUID("aaf32c78-947b-439a-a180-2e144ec37792")
	nvarFile    = mustGUID("cef5b9a3-476d-497f-9fdc-e98143e0422c")
)

// stores finds the stores of an image. The one kind begins with a GUID and may be anywhere, and the other is in a file of a
// volume.
func stores(a *scan.Area) ([]store, error) {
	var all []store
	var patterns []scan.Pattern
	more := false
	for form, is := range map[string]guid{formPlain: plainStore, formSigned: signedStore} {
		patterns = append(patterns, scan.Pattern{Is: is[:], Hit: func(at int64) {
			head := a.Bytes(at, 28)
			// Behind the GUID and the size is a byte that says that the store is in use.
			if head == nil || head[20] != 0x5a {
				return
			}
			size := int64(le.Uint32(head[16:]))
			if size < 28 || size > maxStore {
				return
			}
			if more = more || len(all) == maxStores; more {
				return
			}
			s := store{At: &at, Size: size, Form: form, Variables: []variable{}}
			b := a.Bytes(at, min(size, a.Size-at))
			if int64(len(b)) < size {
				s.Notes = append(s.Notes, "it goes past the end of the image")
			}
			s.standard(b, form == formSigned)
			all = append(all, s)
		}})
	}
	if err := a.Look(patterns, nil); err != nil {
		return nil, err
	}
	found, err := volumes(a)
	if err != nil {
		return nil, err
	}
	for _, f := range flat(found) {
		if f.GUID == nil || *f.GUID != nvarFile || len(f.b) < 24 {
			continue
		}
		if more = more || len(all) == maxStores; more {
			break
		}
		begin := 24
		if f.b[19]&1 != 0 {
			begin = 32
		}
		s := store{At: place(f.At, begin), Size: int64(len(f.b) - begin), Form: formNVAR, Variables: []variable{}}
		s.nvar(f.b[begin:])
		all = append(all, s)
	}
	if more {
		last := &all[len(all)-1]
		last.Notes = append(last.Notes, "there are more stores, which were not read")
	}
	return all, nil
}

// flat returns volumes and files, each before what is in it.
func flat(all []*item) []*item {
	var out []*item
	for _, i := range all {
		out = append(append(out, i), flat(i.Inside)...)
	}
	return out
}

func (s *store) add(v variable, value []byte) bool {
	if len(s.Variables) == maxVariables {
		s.Notes = append(s.Notes, "it has too many variables, and the rest was not read")
		return false
	}
	v.Value, v.size = hex.EncodeToString(value), len(value)
	s.Variables = append(s.Variables, v)
	return true
}

// lost notes that what is in a part of the store was not understood.
func (s *store) lost(from, to int) {
	s.Notes = append(s.Notes, fmt.Sprintf("there is no variable from 0x%x to 0x%x in it: that is damaged, "+
		"or the one before it has a wrong size", from, to))
}

// standard reads the variables of the kind that the open implementation of UEFI has. Behind damage it goes on at the next one.
func (s *store) standard(b []byte, signed bool) {
	head, sizes := 32, 8 // where the sizes of the name and of the value are, which the GUID follows
	if signed {
		head, sizes = 60, 36
	}
	type key struct {
		name string
		id   guid
	}
	written, replaced := map[key]bool{}, map[int]key{}
	used, damaged := len(bytes.TrimRight(b, "\xff")), -1
	for at := 28; at < used; {
		var h []byte
		var name, value int64
		if at+head <= len(b) && le.Uint16(b[at:]) == 0x55aa {
			h = b[at : at+head]
			name, value = int64(le.Uint32(h[sizes:])), int64(le.Uint32(h[sizes+4:]))
		}
		begun := h != nil && h[2] == 0x7f && name == 0xffffffff // its head was not ended
		if begun {
			name, value = 0, 0
		}
		text, ok := "", false
		if h != nil && name+value <= int64(len(b)-at-head) {
			text, _, ok = text16(b[at+head:][:name])
		} else {
			h = nil
		}
		if h == nil || damaged >= 0 && !ok && !begun { // behind damage, only what is right in all is a variable
			if damaged < 0 {
				damaged = at
			}
			at += 4
			continue
		}
		if damaged >= 0 {
			s.lost(damaged, at)
			damaged = -1
		}
		from := at + head
		at = align(from+int(name+value), 4)
		if begun {
			continue
		}
		if !ok {
			s.Notes = append(s.Notes, "a variable of it has a damaged name")
		}
		// Each step of its life clears a bit: 0x3f is written, and 0x3e is about to be replaced.
		state, k := h[2], key{text, guid(h[sizes+8:])}
		switch state {
		case 0x3f:
			written[k] = true
		case 0x3e:
			replaced[len(s.Variables)] = k
		}
		v := variable{Name: text, GUID: &k.id, Attributes: le.Uint32(h[4:]), Deleted: state != 0x3f && state != 0x3e}
		if !s.add(v, b[from+int(name):][:value]) {
			break
		}
	}
	if damaged >= 0 {
		s.lost(damaged, used)
	}
	for i, k := range replaced { // the firmware takes the newer one, if that was written to its end
		s.Variables[i].Deleted = written[k]
	}
}

// The attributes of an entry of the form NVAR.
const (
	nvarText8    = 0x02 // the name has characters of 8 bits
	nvarGUID     = 0x04 // the GUID is in it, and not at the end of the store
	nvarDataOnly = 0x08 // it is a newer value of an entry before it
	nvarMore     = 0x10 // something follows the value, with its size at the end
	nvarValid    = 0x80
)

// nvar reads a chain of entries of the form NVAR. An entry has a name or replaces the value of an earlier one, which says so. The
// GUIDs are in a list that grows from the end of the store towards its beginning.
func (s *store) nvar(b []byte) {
	type entry struct {
		next  int // the entry with its newer value, or 0
		flags byte
		body  []byte
	}
	entries, order := map[int]entry{}, []int(nil)
	at, damaged := 0, -1
	for at < len(b) {
		size := 0
		if at+10 <= len(b) && string(b[at:at+4]) == "NVAR" {
			size = int(le.Uint16(b[at+4:]))
		}
		if size < 10 || size > len(b)-at {
			next := bytes.Index(b[at+1:], []byte("NVAR"))
			if damaged < 0 {
				damaged = at
			}
			if next < 0 {
				break
			}
			at += 1 + next
			continue
		}
		if damaged >= 0 {
			s.lost(damaged, at)
			damaged = -1
		}
		e := entry{flags: b[at+9], body: b[at+10 : at+size]}
		if next := int(b[at+6]) | int(b[at+7])<<8 | int(b[at+8])<<16; next != 0xffffff {
			e.next = at + next
		}
		if e.flags&nvarMore != 0 {
			n := len(e.body)
			if n < 2 || int(le.Uint16(e.body[n-2:])) > n {
				s.Notes = append(s.Notes, "an entry of it is damaged")
			} else {
				e.body = e.body[:n-int(le.Uint16(e.body[n-2:]))]
			}
		}
		entries[at] = e
		order = append(order, at)
		at += size
	}
	lists := 0 // how many GUIDs there are at the end
	for _, at := range order {
		e := entries[at]
		if e.flags&nvarDataOnly != 0 {
			continue
		}
		v := variable{Attributes: uint32(e.flags), Deleted: e.flags&nvarValid == 0}
		body := e.body
		if e.flags&nvarGUID != 0 {
			if len(body) < 16 {
				s.Notes = append(s.Notes, "an entry of it is damaged")
				continue
			}
			v.GUID, body = new(guid(body[:16])), body[16:]
		} else {
			if len(body) < 1 {
				s.Notes = append(s.Notes, "an entry of it is damaged")
				continue
			}
			lists = max(lists, int(body[0])+1)
			if end := len(b) - 16*int(body[0]); end-16 > at {
				v.GUID = new(guid(b[end-16 : end]))
			}
			body = body[1:]
		}
		ok := false
		if e.flags&nvarText8 != 0 {
			var name []byte
			if name, body, ok = bytes.Cut(body, []byte{0}); ok {
				v.Name = string(name)
			}
		} else {
			var n int
			if v.Name, n, ok = text16(body); ok {
				body = body[n:]
			}
		}
		if !ok {
			s.Notes = append(s.Notes, "a variable of it has a damaged name")
			continue
		}
		for last := at; e.next > last; {
			newer, ok := entries[e.next]
			if !ok || newer.flags&nvarDataOnly == 0 {
				s.Notes = append(s.Notes, "the newer value of "+tool.Text(v.Name)+" is not there, and this is an older one")
				break
			}
			last = e.next
			e, body = newer, newer.body
		}
		if !s.add(v, body) {
			return
		}
	}
	// Between the last entry and the GUIDs all is erased.
	if end := len(b) - 16*lists; damaged >= 0 && damaged < end && !filled(b[damaged:min(end, damaged+4)], 0xff) {
		s.lost(damaged, end)
	}
}
