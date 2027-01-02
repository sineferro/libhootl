// SPDX-License-Identifier: BSD-3-Clause

package snmp

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
)

var oids = []struct {
	text string
	want OID
}{
	{"1.3.6.1", OID{1, 3, 6, 1}},
	{".1.3.6.1", OID{1, 3, 6, 1}},
	{"0", OID{0}},
	{"1.4294967295", OID{1, math.MaxUint32}},
	{"1" + strings.Repeat(".1", 127), slices.Repeat(OID{1}, 128)},
	{"", nil},
	{".", nil},
	{"1.", nil},
	{"1..3", nil},
	{"..1", nil},
	{"1.-3", nil},
	{"1.+3", nil},
	{"1.4294967296", nil},
	{"1.3.sysDescr", nil},
	{"1" + strings.Repeat(".1", 128), nil},
}

func TestParseOID(t *testing.T) {
	for _, c := range oids {
		got, err := ParseOID(c.text)
		if !slices.Equal(got, c.want) || (c.want == nil) != errors.Is(err, ErrValue) {
			t.Errorf("%q: %v, %v, want %v", c.text, got, err, c.want)
		}
		if c.want != nil && got.String() != strings.TrimPrefix(c.text, ".") {
			t.Errorf("%q is written as %q", c.text, got)
		}
	}
}

func TestOrder(t *testing.T) {
	ordered := []OID{nil, {0}, {1, 3}, {1, 3, 0}, {1, 3, 1, 5}, {1, 3, 2}, {1, 3, 10}, {2}}
	for i, a := range ordered {
		for j, b := range ordered {
			if got, want := a.Compare(b), max(-1, min(1, i-j)); got != want {
				t.Errorf("%v beside %v: %d, want %d", a, b, got, want)
			}
		}
	}
}

func TestAppend(t *testing.T) {
	column := append(make(OID, 0, 8), 1, 3)
	a, b := column.Append(1), column.Append(2, 3)
	if a.String() != "1.3.1" || b.String() != "1.3.2.3" || column.String() != "1.3" {
		t.Errorf("%v and %v of %v", a, b, column)
	}
}

func FuzzParseOID(f *testing.F) {
	for _, c := range oids {
		f.Add(c.text)
	}
	f.Fuzz(func(t *testing.T, s string) {
		o, err := ParseOID(s)
		if err != nil {
			return
		}
		again, err := ParseOID(o.String())
		if err != nil || !slices.Equal(o, again) || len(o) > maxParts {
			t.Errorf("%q: %v, then %v, %v", s, o, again, err)
		}
	})
}
