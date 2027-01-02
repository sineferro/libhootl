// SPDX-License-Identifier: BSD-3-Clause

package redfish

import "strings"

// NeedsNoLogin says whether a GET of the path is answered to a client that has not logged in.
func NeedsNoLogin(path string) bool {
	switch path {
	case "/redfish", "/redfish/v1", "/redfish/v1/", "/redfish/v1/odata", "/redfish/v1/$metadata":
		return true
	}
	return false
}

// LastSegments returns the last two segments of a path, without its slashes at the ends: the collection and the member, as
// the message ResourceNotFound names them. parent is empty if there is one segment only.
func LastSegments(path string) (parent, name string) {
	path = strings.Trim(path, "/")
	i := strings.LastIndexByte(path, '/')
	name = path[i+1:]
	if i > 0 {
		parent = path[strings.LastIndexByte(path[:i], '/')+1 : i]
	}
	return parent, name
}

// TagNamed says whether list, the entity tags of an If-Match or If-None-Match, names tag. A * names any, weak and strong forms
// of one tag match, and a comma between the quotes of a tag is part of it. Any list names the empty tag, of what has none.
func TagNamed(list, tag string) bool {
	if tag == "" {
		return true
	}
	for list != "" {
		var t string
		if t, list = nextTag(list); t == "*" || t != "" && strings.TrimPrefix(t, "W/") == strings.TrimPrefix(tag, "W/") {
			return true
		}
	}
	return false
}

// nextTag parts the first member of a list of tags from the rest. A quote that is not closed quotes nothing.
func nextTag(list string) (tag, rest string) {
	quoted := false
	end := strings.IndexFunc(list, func(r rune) bool {
		quoted = quoted != (r == '"')
		return r == ',' && !quoted
	})
	if quoted {
		end = strings.IndexByte(list, ',')
	}
	if end < 0 {
		return strings.TrimSpace(list), ""
	}
	return strings.TrimSpace(list[:end]), list[end+1:]
}
