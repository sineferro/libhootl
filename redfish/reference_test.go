// SPDX-License-Identifier: BSD-3-Clause

package redfish_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/encoding/jsondoc"
	"github.com/sineferro/libhootl/redfish"
)

func TestReference(t *testing.T) {
	t.Run("a reference names a clean absolute path", func(t *testing.T) {
		for _, c := range [][2]string{
			{`{"@odata.id":"/redfish/v1/Systems/1"}`, "/redfish/v1/Systems/1"}, {` { "@odata.id" : "/a/" } `, "/a/"},
			{`{"@odata.id":"\/a\/b"}`, "/a/b"}, {`{"\u0040odata.id":"/a"}`, "/a"},
		} {
			v, want := c[0], c[1]
			if got, ok := redfish.Reference([]byte(v)); !ok || got != want {
				t.Errorf("Reference(%s) = %q, %v; want %q", v, got, ok, want)
			}
		}
	})
	t.Run("anything else is none", func(t *testing.T) {
		for _, v := range []string{`{}`, `{"@odata.id":"/a","Name":"x"}`, `{"Name":"x"}`, `{"@odata.id":7}`,
			`{"@odata.id":"a/b"}`, `{"@odata.id":"/a?x=1"}`, `{"@odata.id":"/a#/b"}`, `{"@odata.id":"/a/../b"}`,
			`{"@odata.id":"/a/./b"}`, `{"@odata.id":"/a/%2e%2E/b"}`, `{"@odata.id":"/a/.%2e"}`,
			`{"@odata.id":"/a//b"}`, `{"@odata.id":"https://bmc/a"}`, `["/a"]`, `"/a"`,
			`{"@odata.id":"/a","@odata.id":"/a"}`, `{"@odata.id":"/a"} {}`} {
			if got, ok := redfish.Reference([]byte(v)); ok {
				t.Errorf("Reference(%s) = %q, want none", v, got)
			}
		}
	})
}

func TestSamePath(t *testing.T) {
	for _, same := range [][2]string{{"/a/b", "/a/b"}, {"/a//", "/a"}, {"/a/?x=1", "/a?y"}, {"/a#/b", "/a"},
		{"/a/#b?c", "/a?d#e"}, {"/", ""}, {"http://h/a/", "http://h/a"}} {
		if !redfish.SamePath(same[0], same[1]) || !redfish.SamePath(same[1], same[0]) {
			t.Errorf("SamePath(%q, %q) = false", same[0], same[1])
		}
	}
	for _, other := range [][2]string{{"/a/b", "/a"}, {"/a", "/A"}, {"http://h/a", "/a"}, {"//a", "/a"}} {
		if redfish.SamePath(other[0], other[1]) {
			t.Errorf("SamePath(%q, %q) = true", other[0], other[1])
		}
	}
}

func TestLocal(t *testing.T) {
	for link, want := range map[string]string{
		"https://bmc.example:8443/redfish/v1/Systems/1?a#/b": "/redfish/v1/Systems/1?a#/b",
		"http://192.0.2.1/redfish":                           "/redfish",
		"https://bmc.example?$top=1":                         "?$top=1",
		"https://bmc.example":                                "",
		"/redfish/v1":                                        "/redfish/v1",
		"/redfish?at=http://bmc/a":                           "/redfish?at=http://bmc/a",
		"ftp://bmc.example/image":                            "ftp://bmc.example/image",
		"//bmc.example/redfish":                              "//bmc.example/redfish",
	} {
		if got := redfish.Local(link); got != want {
			t.Errorf("Local(%q) = %q, want %q", link, got, want)
		}
	}
}

func FuzzReference(f *testing.F) {
	f.Add([]byte(`{"@odata.id":"/redfish/v1/Systems/1"}`))
	f.Add([]byte(`{"@odata.id":"/a/../b"}`))
	f.Add([]byte(`{"@odata.id":"/a","@odata.id":"/a"}`))
	f.Fuzz(func(t *testing.T, v []byte) {
		p, ok := redfish.Reference(v)
		if !ok {
			return
		}
		ms, err := jsondoc.Members(v)
		if err != nil || len(ms) != 1 || ms[0].Name != "@odata.id" || !strings.HasPrefix(p, "/") ||
			strings.ContainsAny(p, "?#") || strings.Contains(p, "//") ||
			slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool { return s == "." || s == ".." }) {
			t.Fatalf("%.80q names %q as a reference", v, p)
		}
	})
}
