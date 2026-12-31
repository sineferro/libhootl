// SPDX-License-Identifier: BSD-3-Clause

package redfish_test

import (
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/encoding/jsondoc"
	"github.com/sineferro/libhootl/redfish"
)

// nested has values in one another, and names that a pointer has to escape.
const nested = `{"A" : {"b/c":1, "d~e": [10 , {"F":"x"}]}, "G":"y", "H":{"":{"i":null}}}`

var errNone = errors.New("no value")

// report is a metric report whose entries hold every case: a property of its own, a property two entries share with
// their ids apart, an entry with no property, one with no value, and one whose property is not a string.
const report = `{"Id":"R","MetricValues":[` +
	`{"MetricId":"T","MetricProperty":"/p#/a","MetricValue":"1","Timestamp":"t"},` +
	`{"MetricId":"U","MetricProperty":"/p#/b","MetricValue":"2"},` +
	`{"MetricProperty":"/p#/b","MetricId":"V","MetricValue":"3"},` +
	`{"MetricId":"W","MetricValue":"4"},` +
	`{"MetricId":"X","MetricProperty":"/p#/e"},` +
	`{"MetricId":"Y","MetricProperty":7,"MetricValue":"6"}]}`

// metricValue is where the MetricValue sits of the one entry of body that reports property, and whose MetricId is id where
// id is given, by LocateAddresses alone.
func metricValue(body []byte, property, id string) (jsondoc.Span, error) {
	spans, found, err := redfish.LocateAddresses(body, []redfish.Address{{Property: property, ID: id}})
	switch {
	case err != nil:
		return jsondoc.Span{}, err
	case !found[0]:
		return jsondoc.Span{}, errNone
	}
	return spans[0], nil
}

func TestMetricValue(t *testing.T) {
	t.Run("an entry is named by its property, and by its id where two share the property", func(t *testing.T) {
		for _, c := range []struct{ property, id, want string }{
			{"/p#/a", "", `"1"`}, {"/p#/a", "T", `"1"`}, {"/p#/b", "U", `"2"`}, {"/p#/b", "V", `"3"`},
		} {
			s, err := metricValue([]byte(report), c.property, c.id)
			if err != nil || report[s.Start:s.End] != c.want {
				t.Errorf("MetricValue(%q, %q) = %+v %v, want %q", c.property, c.id, s, err, c.want)
			}
		}
	})
	t.Run("a tie left open, an id that is not the entry's, or an entry not there is refused", func(t *testing.T) {
		for _, c := range []struct{ property, id string }{
			{"/p#/b", ""}, {"/p#/a", "U"}, {"/p#/c", ""}, {"", "W"}, {"", ""}, {"/p#/e", ""}, {"7", ""}, {"/p#/b", "W"},
		} {
			if s, err := metricValue([]byte(report), c.property, c.id); !errors.Is(err, errNone) {
				t.Errorf("MetricValue(%q, %q) = %+v %v, want none", c.property, c.id, s, err)
			}
		}
	})
	t.Run("a body with no list of entries is refused", func(t *testing.T) {
		for _, body := range []string{`{"Id":"R"}`, `{"MetricValues":{"MetricProperty":"/p#/a","MetricValue":"1"}}`,
			`{"MetricValues":["/p#/a"]}`, `[{"MetricProperty":"/p#/a","MetricValue":"1"}]`, `{"MetricValues":[`} {
			if s, err := metricValue([]byte(body), "/p#/a", ""); err == nil {
				t.Errorf("MetricValue in %q = %+v, want refused", body, s)
			}
		}
	})
}

func TestLocateAddresses(t *testing.T) {
	t.Run("an entry's value and places in the list of entries, asked for at once, are each located", func(t *testing.T) {
		as := []redfish.Address{{Pointer: "/MetricValues"}, {Pointer: "/MetricValues/1/MetricValue"}, {Property: "/p#/a"}}
		spans, found, err := redfish.LocateAddresses([]byte(report), as)
		if err != nil {
			t.Fatal(err)
		}
		whole := report[strings.IndexByte(report, '[') : len(report)-1]
		for i, want := range []string{whole, `"2"`, `"1"`} {
			if !found[i] || report[spans[i].Start:spans[i].End] != want {
				t.Errorf("%+v = %+v %v, want %q", as[i], spans[i], found[i], want)
			}
		}
	})
}

// Neither an entry that is broken nor one that is not asked for hides those after it.
func TestLocateAddressesPastOthers(t *testing.T) {
	const body = `{"MetricValues":[7,{"MetricProperty":7},{"MetricProperty":"/b","MetricValue":0},` +
		`{"MetricValue":1,"MetricProperty":"/a"},{"MetricProperty":"/c","MetricValue":2}]}`
	as := []redfish.Address{{Property: "/a"}, {Property: "/none"}, {Property: "/c"}, {Pointer: "/MetricValues/0", Property: "/a"},
		{Pointer: "/MetricValues/0", ID: "T"}, {ID: "T"}, {}}
	spans, found, err := redfish.LocateAddresses([]byte(body), as)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"1", "", "2", "", "", "", ""} {
		if got := body[spans[i].Start:spans[i].End]; got != want || found[i] != (want != "") {
			t.Errorf("%+v is %q, %v; want %q", as[i], got, found[i], want)
		}
	}
}

// FuzzLocateAddresses holds that whatever is asked for at once, each address is answered as when it is asked for alone.
func FuzzLocateAddresses(f *testing.F) {
	f.Add([]byte(nested), "/A", "/A/d~0e", "/A/d~0e/1/F", "")
	f.Add([]byte(nested), "/A/d~0e/1", "/A/b~1c", "/A/d~0e/2", "")
	f.Add([]byte(nested), "/H", "/H//i", "/G/0", "")
	f.Add([]byte(report), "/MetricValues", "/MetricValues/1/MetricValue", "/Id", "/p#/a")
	f.Add([]byte(`{"A":{"B":[{"C":{}}]}}`), "/A", "/A/B/0", "/A/B/0/C", "")
	f.Add([]byte(`{"A":{"B":1,"B":2}}`), "/A", "/A/B", "", "")
	f.Add([]byte(`{"A":[{"B":1}`), "/A", "/A/0/B", "", "")
	f.Add([]byte(`{"A":`+strings.Repeat("[", 80)+strings.Repeat("]", 80)+`}`), "/A", "/A/0/0", "/A/0/0/0", "")
	f.Fuzz(func(t *testing.T, body []byte, one, two, three, property string) {
		parent := one[:max(strings.LastIndexByte(one, '/'), 0)]
		as := []redfish.Address{{Pointer: one}, {Pointer: two}, {Pointer: three}, {Pointer: parent}, {Property: property}}
		spans, found, err := redfish.LocateAddresses(body, as)
		for i, a := range as {
			var alone jsondoc.Span
			var e error
			switch {
			case a.Property != "":
				alone, e = metricValue(body, a.Property, "")
			default:
				alone, e = jsondoc.Locate(body, a.Pointer)
				if e != nil && !errors.Is(e, jsondoc.ErrShape) {
					e = errNone
				}
			}
			switch {
			case err != nil:
				if e == nil || errors.Is(e, errNone) {
					t.Fatalf("%+v alone = %v, and refused among others: %v", a, e, err)
				}
			case e == nil:
				if !found[i] || spans[i] != alone || !jsontext.Value(body[alone.Start:alone.End]).IsValid() {
					t.Fatalf("%+v = %+v %v among others, %+v alone", a, spans[i], found[i], alone)
				}
			case !errors.Is(e, errNone) || found[i]:
				t.Fatalf("%+v = %v among others, %v alone", a, found[i], e)
			}
		}
	})
}
