// SPDX-License-Identifier: BSD-3-Clause

package redfish_test

import (
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/redfish"
	"github.com/sineferro/libhootl/redfish/redfishtest"
)

func TestIsMember(t *testing.T) {
	for pointer, want := range map[string]bool{
		"/Members/0/@odata.id":         true,
		"/Members/120/@odata.id":       true,
		"/Members//@odata.id":          false,
		"/Members/-1/@odata.id":        false,
		"/Members/first/@odata.id":     false,
		"/Members/0/Links/@odata.id":   false,
		"/Members/0":                   false,
		"/Members@odata.nextLink":      false,
		"/Links/Members/0/@odata.id":   false,
		"/Links/ManagedBy/0/@odata.id": false,
	} {
		if got := redfish.IsMember(pointer); got != want {
			t.Errorf("IsMember(%q) = %t", pointer, got)
		}
	}
}

func TestLinks(t *testing.T) {
	t.Run("every kind of link, in order", func(t *testing.T) {
		body := `{
  "@odata.id": "\/redfish\/v1\/Chassis\/1",
  "@odata.context": "/redfish/v1/$metadata#Chassis.Chassis",
  "Power": {"@odata.id": "/redfish/v1/Chassis/1/Power"},
  "Links": {"ManagedBy": [{"@odata.id": "/redfish/v1/Managers/1"}, {"@odata.id": "/redfish/v1/Managers/1"}]},
  "a/b~c": {"@odata.id": "/redfish/v1/Odd"},
  "Members@odata.nextLink": "/redfish/v1/Chassis/1/Sensors?$skip=2",
  "Nested": {"@odata.nextLink": "/redfish/v1/Next", "Location": [{"Uri": "/redfish/v1/NotTopLevel"}]},
  "Actions": {"#Chassis.Reset": {"target": "/redfish/v1/Chassis/1/Actions/Chassis.Reset",
    "@Redfish.ActionInfo": "/redfish/v1/Chassis/1/ResetActionInfo"},
    "Oem": {"#Oem.Dump": {"target": "/redfish/v1/Chassis/1/Actions/Oem/Oem.Dump"}}},
  "Location": [{"Language": "en", "Uri": "/redfish/v1/Registries/Base/Base.json", "PublicationUri": "https://www.dmtf.org/x.json",
    "Deeper": {"Uri": "/redfish/v1/NotDirect"}}],
  "Other": {"Uri": "/redfish/v1/NotARegistry", "target": "/not/an/action", "Name": "/redfish/v1/NotALink"},
  "Links": {"Oem": {"Actions": {"#Oem.Deep": {"target": "/redfish/v1/Oem/Deep"}}}},
  "EventService": {"ServerSentEventUri": "/redfish/v1/EventService/SSE"},
  "Update": {"HttpPushUri": "/FWUpdate", "MultipartHttpPushUri": "/redfish/v1/UpdateService/upload"},
  "Entry": {"AdditionalDataURI": "/redfish/v1/LogServices/Dump/Entries/1/attachment"},
  "Media": {"Image": "/redfish/v1/UpdateService/LocalImageStore/49", "ImageName": "/not/a/link", "Images": "/not/a/link"},
  "Console": {"ConsoleURI": "/redfish/v1/Systems/1/Console", "SupportUrl": "/redfish/v1/Support", "DocURL": "//docs.example/x",
    "TargetUri": "/redfish/v1/Target", "SupportsOneTimeURL": true, "uri": "/not/a/link", "url": "/not/a/link", "URIs": "/no"},
  "Empty": {"@odata.id": ""},
  "Odd": {"@odata.id": 7, "Image": null, "HttpPushUri": ["/not/a/string"]},
  "Huge": 1e400
}`
		want := []redfish.Link{
			{Pointer: "/@odata.id", Raw: "/redfish/v1/Chassis/1"},
			{Pointer: "/Power/@odata.id", Raw: "/redfish/v1/Chassis/1/Power"},
			{Pointer: "/Links/ManagedBy/0/@odata.id", Raw: "/redfish/v1/Managers/1"},
			{Pointer: "/Links/ManagedBy/1/@odata.id", Raw: "/redfish/v1/Managers/1"},
			{Pointer: "/a~1b~0c/@odata.id", Raw: "/redfish/v1/Odd"},
			{Pointer: "/Members@odata.nextLink", Raw: "/redfish/v1/Chassis/1/Sensors?$skip=2"},
			{Pointer: "/Nested/@odata.nextLink", Raw: "/redfish/v1/Next"},
			{Pointer: "/Nested/Location/0/Uri", Raw: "/redfish/v1/NotTopLevel", Kind: "uri"},
			{Pointer: "/Actions/#Chassis.Reset/target", Raw: "/redfish/v1/Chassis/1/Actions/Chassis.Reset", Kind: "action"},
			{Pointer: "/Actions/#Chassis.Reset/@Redfish.ActionInfo", Raw: "/redfish/v1/Chassis/1/ResetActionInfo"},
			{Pointer: "/Actions/Oem/#Oem.Dump/target", Raw: "/redfish/v1/Chassis/1/Actions/Oem/Oem.Dump", Kind: "action"},
			{Pointer: "/Location/0/Uri", Raw: "/redfish/v1/Registries/Base/Base.json"},
			{Pointer: "/Location/0/PublicationUri", Raw: "https://www.dmtf.org/x.json", Kind: "uri"},
			{Pointer: "/Location/0/Deeper/Uri", Raw: "/redfish/v1/NotDirect", Kind: "uri"},
			{Pointer: "/Other/Uri", Raw: "/redfish/v1/NotARegistry", Kind: "uri"},
			{Pointer: "/Links/Oem/Actions/#Oem.Deep/target", Raw: "/redfish/v1/Oem/Deep", Kind: "action"},
			{Pointer: "/EventService/ServerSentEventUri", Raw: "/redfish/v1/EventService/SSE", Kind: "sse"},
			{Pointer: "/Update/HttpPushUri", Raw: "/FWUpdate", Kind: "upload"},
			{Pointer: "/Update/MultipartHttpPushUri", Raw: "/redfish/v1/UpdateService/upload", Kind: "upload"},
			{Pointer: "/Entry/AdditionalDataURI", Raw: "/redfish/v1/LogServices/Dump/Entries/1/attachment", Kind: "attachment"},
			{Pointer: "/Media/Image", Raw: "/redfish/v1/UpdateService/LocalImageStore/49", Kind: "image"},
			{Pointer: "/Console/ConsoleURI", Raw: "/redfish/v1/Systems/1/Console", Kind: "uri"},
			{Pointer: "/Console/SupportUrl", Raw: "/redfish/v1/Support", Kind: "uri"},
			{Pointer: "/Console/DocURL", Raw: "//docs.example/x", Kind: "uri"},
			{Pointer: "/Console/TargetUri", Raw: "/redfish/v1/Target", Kind: "uri"},
			{Pointer: "/Empty/@odata.id", Raw: ""},
		}
		got, err := redfish.Links([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Links =\n%v\nwant\n%v", got, want)
		}
		if ref := redfish.ParseRef("https://www.dmtf.org/x.json"); !ref.External {
			t.Errorf("the PublicationUri parses to %+v, want it external", ref)
		}

		registry, err := os.ReadFile(redfishtest.Path(redfishtest.Rackmount + "/Registries/Base.1.5.0/index.json"))
		if err != nil {
			t.Fatal(err)
		}
		want = []redfish.Link{
			{Pointer: "/Location/0/PublicationUri", Raw: "https://redfish.contoso.org/registries/Base.1.5.0.json", Kind: "uri"},
			{Pointer: "/Location/0/Uri", Raw: "/redfish/v1/Registries/Base.1.5.0.json"},
			{Pointer: "/@odata.id", Raw: "/redfish/v1/Registries/Base.1.5.0"},
		}
		if got, err := redfish.Links(registry); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("Links(the mockup's registry file) = %v, %v; want %v", got, err, want)
		}
	})

	t.Run("a Uri outside a top-level Location entry is not a registry's", func(t *testing.T) {
		for body, pointer := range map[string]string{
			`{"Location": {"Uri": "/an/object/not/an/array"}}`:               "/Location/Uri",
			`{"Location": {"0": {"Uri": "/an/object/keyed/like/an/index"}}}`: "/Location/0/Uri",
			`{"Location": [[{"Uri": "/an/array/in/the/array"}]]}`:            "/Location/0/0/Uri",
			`{"Other": [{"Uri": "/another/top-level/array"}]}`:               "/Other/0/Uri",
		} {
			if l, err := redfish.Links([]byte(body)); err != nil || len(l) != 1 || l[0].Pointer != pointer || l[0].Kind != "uri" {
				t.Errorf("Links(%s) = %v, %v; want the Uri at %s, skipped by rule uri", body, l, err, pointer)
			}
		}
	})

	t.Run("a body nested deeper than 64 levels gives no links", func(t *testing.T) {
		nest := func(levels int) string {
			return strings.Repeat(`{"a":`, levels-1) + `{"@odata.id":"/redfish/v1/x"}` + strings.Repeat("}", levels-1)
		}
		if l, err := redfish.Links([]byte(nest(64))); err != nil || len(l) != 1 {
			t.Errorf("Links(a link 64 objects deep) = %v, %v; want the link", l, err)
		}
		if l, err := redfish.Links([]byte(nest(65))); err == nil {
			t.Errorf("Links(a link 65 objects deep) = %v, want an error", l)
		}
		beside := func(arrays int) string {
			return `{"@odata.id":"/redfish/v1/x","Deep":` + strings.Repeat("[", arrays) + strings.Repeat("]", arrays) + `}`
		}
		if l, err := redfish.Links([]byte(beside(64))); err == nil {
			t.Errorf("Links(a link beside arrays 65 levels deep) = %v, want an error", l)
		}
		if l, err := redfish.Links([]byte(beside(63))); err != nil || len(l) != 1 {
			t.Errorf("Links(a link beside arrays 64 levels deep) = %v, %v; want the link", l, err)
		}
	})

	t.Run("a body holding a link whose pointer is over 1 KiB gives no links", func(t *testing.T) {
		// The pointer is escaped: a / in a key takes two bytes.
		const tail = len("/") + len("/@odata.id")
		key := strings.Repeat("k", 1024-tail-2) + "/"
		at := func(key string) string { return `{"` + key + `":{"@odata.id":"/redfish/v1/x"}}` }
		if l, err := redfish.Links([]byte(at(key))); err != nil || len(l) != 1 || len(l[0].Pointer) != 1024 {
			t.Errorf("Links(a link at a pointer of 1024 bytes) = %v, %v; want the link", l, err)
		}
		if l, err := redfish.Links([]byte(at("k" + key))); err == nil {
			t.Errorf("Links(a link at a pointer of 1025 bytes) = %v, want an error", l)
		}
		long := strings.Repeat("k", 4096)
		body := `{"@odata.id":"/redfish/v1/x","` + long + `":{"` + long + `":1, "Name":"/redfish/v1/y"}}`
		if l, err := redfish.Links([]byte(body)); err != nil || len(l) != 1 {
			t.Errorf("Links(a long key with no link under it) = %v, %v; want the one link", l, err)
		}
	})

	t.Run("refuses a body that is not one JSON value", func(t *testing.T) {
		for name, body := range map[string]string{
			"not JSON":            "<html>404</html>",
			"cut short":           `{"@odata.id": "/a"`,
			"more after the body": `{"@odata.id": "/a"} x`,
			"two bodies":          `{"@odata.id": "/a"}{"@odata.id": "/b"}`,
		} {
			if l, err := redfish.Links([]byte(body)); err == nil {
				t.Errorf("Links(%s) = %v, want an error", name, l)
			}
		}
	})
}

func TestReadResource(t *testing.T) {
	intp := func(n int) *int { return &n }
	for body, want := range map[string]redfish.Resource{
		`{"@odata.type":"#LogEntryCollection.LogEntryCollection","Members@odata.count":3,"Members":[]}`: {
			ODataType: "#LogEntryCollection.LogEntryCollection", Count: intp(3), EmptyMembers: true},
		`{"Members":[{"@odata.id":"/redfish/v1/x"}],"Members@odata.count":0}`: {
			Links: []redfish.Link{{Pointer: "/Members/0/@odata.id", Raw: "/redfish/v1/x"}}, Count: intp(0), Members: 1},
		`{"Members":[1,{},[]]}`:  {Members: 3},
		`{"Members":{}}`:         {},
		`{"Members":null}`:       {},
		`{"Members":"[]"}`:       {},
		`{"Oem":{"Members":[]}}`: {},
		`{"Oem":{"@odata.type":"#X.Y","Members@odata.count":2,"Members":[1]}}`: {},
		`{"@odata.type":7}`:                                   {},
		`{"Members@odata.count":"12"}`:                        {},
		`{"Members@odata.count":2.5}`:                         {},
		`{"Members@odata.count":-1}`:                          {Count: intp(-1)},
		`{"Members@odata.count":-0}`:                          {Count: intp(0)},
		`{"Members@odata.count":1e2}`:                         {},
		`{"Members@odata.count":99999999999999999999}`:        {},
		`{"Members":[],"Members":[1]}`:                        {Members: 1},
		`{"Members":[1],"Members":[]}`:                        {EmptyMembers: true},
		`{"@odata.type":"#A.A","@odata.type":"#B.B"}`:         {ODataType: "#B.B"},
		`{"Members@odata.count":4,"Members@odata.count":"4"}`: {},
		`[{"@odata.type":"#A.A","Members":[]}]`:               {},
	} {
		got, err := redfish.ReadResource([]byte(body), math.MaxInt, math.MaxInt64)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ReadResource(%s) = %+v, %v; want %+v", body, got, err, want)
		}
	}
	if got, err := redfish.ReadResource([]byte(`{"@odata.type":"#A.A","Members":[]`), math.MaxInt, math.MaxInt64); err == nil {
		t.Errorf("Parse(a body cut short) = %+v, want an error", got)
	}

	three := `{"@odata.id":"/a","B":{"@odata.id":"/b"},"C":{"@odata.id":"/c"},"Members":[],"Members@odata.count":1,` +
		`"@odata.type":"#T.T"}`
	all := []redfish.Link{{Pointer: "/@odata.id", Raw: "/a"}, {Pointer: "/B/@odata.id", Raw: "/b"},
		{Pointer: "/C/@odata.id", Raw: "/c"}}
	kept := func(n int) redfish.Resource {
		want := redfish.Resource{Links: all[:n], Cut: n < 3, ODataType: "#T.T", Count: intp(1), EmptyMembers: true}
		if n == 0 {
			want.Links = nil
		}
		return want
	}
	for most := range 5 {
		if got, err := redfish.ReadResource([]byte(three), most, math.MaxInt64); err != nil ||
			!reflect.DeepEqual(got, kept(min(most, 3))) {
			t.Errorf("Parse(three links, at most %d) = %+v, %v; want %+v", most, got, err, kept(min(most, 3)))
		}
	}
	// Each link has the bytes of its pointer and its own: 12, then 14, then 14.
	for room, n := range map[int64]int{0: 0, 11: 0, 12: 1, 25: 1, 26: 2, 39: 2, 40: 3} {
		if got, err := redfish.ReadResource([]byte(three), math.MaxInt, room); err != nil || !reflect.DeepEqual(got, kept(n)) {
			t.Errorf("Parse(three links, room %d) = %+v, %v; want %+v", room, got, err, kept(n))
		}
	}
	// The third link would fit in the room that the second is too large for.
	uneven := `{"A":{"@odata.id":"/a"},"B":{"@odata.id":"/` + strings.Repeat("b", 50) + `"},"C":{"@odata.id":"/c"}}`
	if got, err := redfish.ReadResource([]byte(uneven), math.MaxInt, 40); err != nil || len(got.Links) != 1 || !got.Cut {
		t.Errorf("a large link between small ones = %+v, %v; want only the first", got, err)
	}
	long := `{"@odata.id":"/a","` + strings.Repeat("k", 1024) + `":{"@odata.id":"/b"}}`
	if got, err := redfish.ReadResource([]byte(long), 1, math.MaxInt64); err == nil {
		t.Errorf("Parse(a link past the most kept, at a pointer over 1 KiB) = %+v, want an error", got)
	}
	many := func(key string) []byte {
		var b strings.Builder
		for i := range 200 {
			fmt.Fprintf(&b, `,"L%03d":{"%s":"/redfish/v1/x"}`, i, key)
		}
		return []byte("{" + b.String()[1:] + "}")
	}
	allocs := func(body []byte) float64 {
		return testing.AllocsPerRun(10, func() { _, _ = redfish.ReadResource(body, 0, 0) })
	}
	if links, none := allocs(many("@odata.id")), allocs(many("@odata.ix")); links > none+5 {
		t.Errorf("Parse keeping no link allocated %v times for 200 links, %v for none; want nothing built for a link "+
			"it does not keep", links, none)
	}
}

func TestParseRef(t *testing.T) {
	for raw, want := range map[string]redfish.Ref{
		"/redfish/v1/Chassis/1":          {Key: "/redfish/v1/Chassis/1"},
		"/redfish/v1/Chassis/1/":         {Key: "/redfish/v1/Chassis/1", Slash: true},
		"/redfish/v1/Power#/Voltages/0":  {Key: "/redfish/v1/Power", Fragment: true},
		"/redfish/v1/Power/#/Voltages/0": {Key: "/redfish/v1/Power", Fragment: true, Slash: true},
		"/redfish/v1/Power#/Fans/":       {Key: "/redfish/v1/Power", Fragment: true},
		"/":                              {Key: "/"},
		"/redfish/v1//":                  {Key: "/redfish/v1", Slash: true},
		"0//":                            {Key: "0", Slash: true},
		"/redfish/v1/Logs///?$skip=50#/": {Key: "/redfish/v1/Logs?$skip=50", Slash: true, Fragment: true},
		"/redfish/v1/Logs?$skip=50":      {Key: "/redfish/v1/Logs?$skip=50"},
		"/redfish/v1/Logs/?$skip=50":     {Key: "/redfish/v1/Logs?$skip=50", Slash: true},
		"/redfish/v1/A%20B":              {Key: "/redfish/v1/A%20B"},
		"/redfish/v1/Logs/a:b":           {Key: "/redfish/v1/Logs/a:b"},
		"/x?u=http://h/":                 {Key: "/x?u=http://h/"},
		"/x?":                            {Key: "/x?"},
		":x":                             {Key: ":x"},
		"1a:b":                           {Key: "1a:b"},
		"https://pdu.example/redfish/v1": {Key: "https://pdu.example/redfish/v1", External: true},
		"HTTP://pdu.example/x/":          {Key: "HTTP://pdu.example/x/", External: true},
		"redfish+x://h/p":                {Key: "redfish+x://h/p", External: true},
		"x-y.z://h/p":                    {Key: "x-y.z://h/p", External: true},
		"urn:dmtf:x":                     {Key: "urn:dmtf:x", External: true},
		"//pdu.example/x":                {Key: "//pdu.example/x", External: true},
	} {
		if got := redfish.ParseRef(raw); got != want {
			t.Errorf("ParseRef(%q) = %+v, want %+v", raw, got, want)
		}
		if n := testing.AllocsPerRun(10, func() { redfish.ParseRef(raw) }); n != 0 && !want.Slash {
			t.Errorf("ParseRef(%q) allocated %v times; a key not trimmed is a part of the link, not a copy", raw, n)
		}
		if again := redfish.ParseRef(want.Key); again.Key != want.Key || again.Slash {
			t.Errorf("ParseRef(%q) = %+v, but a key must parse to itself", want.Key, again)
		}
	}
}
