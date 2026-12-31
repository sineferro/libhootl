// SPDX-License-Identifier: BSD-3-Clause

package numbered_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/encoding/numbered"
)

const most = 12

var cases = []struct {
	text string
	want []string
	err  error
}{
	{"gpu{1..3}", []string{"gpu1", "gpu2", "gpu3"}, nil},
	{"r1/{38..39,3..4}", []string{"r1/38", "r1/39", "r1/3", "r1/4"}, nil},
	{"row-{1,3}", []string{"row-1", "row-3"}, nil},
	{"vms/{0}.yaml", []string{"vms/0.yaml"}, nil},
	{"{9..10}", []string{"9", "10"}, nil},
	{"n{1..12}", strings.Fields("n1 n2 n3 n4 n5 n6 n7 n8 n9 n10 n11 n12"), nil},
	{"gpu1", nil, numbered.ErrRange},
	{"e{1..2}-{1..2}", nil, numbered.ErrRange},
	{"e{1..2", nil, numbered.ErrRange},
	{"e1..2}", nil, numbered.ErrRange},
	{"e{{1..2}}", nil, numbered.ErrRange},
	{"e}1{2}", nil, numbered.ErrRange},
	{"e{}", nil, numbered.ErrNumber},
	{"e{2..1}", nil, numbered.ErrNumber},
	{"e{1..2,}", nil, numbered.ErrNumber},
	{"e{1..}", nil, numbered.ErrNumber},
	{"e{01..02}", nil, numbered.ErrNumber},
	{"e{-1..2}", nil, numbered.ErrNumber},
	{"e{+1}", nil, numbered.ErrNumber},
	{"e{a..b}", nil, numbered.ErrNumber},
	{"e{1..13}", nil, numbered.ErrMany},
	{"e{1..2,1..11}", nil, numbered.ErrMany},
	{"e{0..9223372036854775807}", nil, numbered.ErrMany},
	{"e{1..99999999999999999999}", nil, numbered.ErrNumber},
}

func TestExpand(t *testing.T) {
	for _, c := range cases {
		got, err := numbered.Expand(c.text, most)
		if !slices.Equal(got, c.want) || !errors.Is(err, c.err) {
			t.Errorf("Expand(%q) = %q, %v, want %q, %v", c.text, got, err, c.want, c.err)
		}
	}
}

// FuzzExpand holds whatever is read to the bound, and to what the text is without its range.
func FuzzExpand(f *testing.F) {
	for _, c := range cases {
		f.Add(c.text, most)
	}
	f.Fuzz(func(t *testing.T, text string, most int) {
		most %= 1 << 12
		got, err := numbered.Expand(text, most)
		if (err == nil) != (len(got) > 0) || len(got) > max(most, 0) {
			t.Fatalf("%d of at most %d, and %v", len(got), most, err)
		}
		if err == nil && !numbered.Ranged(text) {
			t.Fatal("read a text with no range")
		}
		before, _, _ := strings.Cut(text, "{")
		_, after, _ := strings.Cut(text, "}")
		for _, name := range got {
			if !strings.HasPrefix(name, before) || !strings.HasSuffix(name, after) || numbered.Ranged(name) {
				t.Fatalf("%q stands for %q", text, name)
			}
		}
	})
}
