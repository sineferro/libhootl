// SPDX-License-Identifier: BSD-3-Clause

package redfish_test

import (
	"testing"

	"github.com/sineferro/libhootl/redfish"
)

var tagLists = map[string]struct {
	list, tag string
	want      bool
}{
	"the one tag":                  {`"a"`, `"a"`, true},
	"another tag":                  {`"b"`, `"a"`, false},
	"the second of a list":         {`"b" , W/"a"`, `"a"`, true},
	"a weak tag of the resource":   {`"a"`, `W/"a"`, true},
	"any":                          {`*`, `"a"`, true},
	"a comma within the tag":       {`"a,b"`, `"a,b"`, true},
	"a comma within a weak one":    {`"c", W/"a,b"`, `"a,b"`, true},
	"a part of a tag with a comma": {`"x,*,y"`, `"a"`, false},
	"a tag after one with a comma": {`"a,b","c"`, `"c"`, true},
	"tags with no marks":           {`b, a`, `a`, true},
	"a mark that is not closed":    {`"b, a`, `a`, true},
	"empty members":                {`, ,"a",`, `"a"`, true},
	"nothing":                      {``, `"a"`, false},
	"a resource that has no tag":   {`"b"`, ``, true},
}

func TestTagNamed(t *testing.T) {
	for name, c := range tagLists {
		if got := redfish.TagNamed(c.list, c.tag); got != c.want {
			t.Errorf("%s: TagNamed(%s, %s) = %v, want %v", name, c.list, c.tag, got, c.want)
		}
	}
}

func FuzzTagNamed(f *testing.F) {
	for _, c := range tagLists {
		f.Add(c.list, c.tag)
	}
	f.Fuzz(func(t *testing.T, list, tag string) {
		if !redfish.TagNamed("*,"+list, tag) {
			t.Error("a * that begins a list names every tag")
		}
		if got := redfish.TagNamed(","+list, tag); got != redfish.TagNamed(list, tag) {
			t.Errorf("an empty member changed the answer to %v", got)
		}
	})
}

func TestNeedsNoLogin(t *testing.T) {
	for path, want := range map[string]bool{"/redfish": true, "/redfish/v1": true, "/redfish/v1/": true,
		"/redfish/v1/odata": true, "/redfish/v1/$metadata": true,
		"/redfish/": false, "/redfish/v1/Systems": false, "/redfish/v1/odata/": false, "": false} {
		if got := redfish.NeedsNoLogin(path); got != want {
			t.Errorf("NeedsNoLogin(%q) = %v", path, got)
		}
	}
}

func TestLastSegments(t *testing.T) {
	for path, want := range map[string][2]string{
		"/redfish/v1/Systems/1":  {"Systems", "1"},
		"/redfish/v1/Systems/1/": {"Systems", "1"},
		"/redfish":               {"", "redfish"},
		"":                       {"", ""},
	} {
		if parent, name := redfish.LastSegments(path); [2]string{parent, name} != want {
			t.Errorf("LastSegments(%q) = %q, %q", path, parent, name)
		}
	}
}
