// SPDX-License-Identifier: BSD-3-Clause

package configspace

import (
	"fmt"
	"strings"
	"testing"
)

type about = Description // for the lines of the tables below

// refused gives the words of a panic, or nothing.
func refused(do func()) (why string) {
	defer func() {
		if r := recover(); r != nil {
			why = fmt.Sprint(r)
		}
	}()
	do()
	return ""
}

func TestDescriptionsThatFit(t *testing.T) {
	for name, change := range map[string]func(*about){
		"nothing but an ID":                func(d *about) { *d = Description{Vendor: 1} },
		"the smallest BAR":                 func(d *about) { d.BARs[2].Size, d.Vectors = 16, 0 },
		"a list that ends with a Wide BAR": func(d *about) { d.BARs[2].Wide = true },
		"the largest BAR of 32 bits":       func(d *about) { d.BARs[2].Size = 1 << 31 },
		"the largest BAR of 64 bits":       func(d *about) { d.BARs[0].Size = 1 << 63 },
		"a Wide BAR in the last two":       func(d *about) { d.BARs = append(d.BARs, BAR{}, BAR{Size: 16, Wide: true}, BAR{}) },
		"every vector":                     func(d *about) { d.Vectors, d.Table.Offset = 2048, 0 },
		"a table up to the BAR's end":      func(d *about) { d.Table = Place{2, 16<<10 - 64*16} },
		"bits right after the table":       func(d *about) { d.Table, d.Pending = Place{2, 0}, Place{2, 64 * 16} },
		"a table right after the bits":     func(d *about) { d.Table, d.Pending = Place{2, 8}, Place{2, 0} },
		"no vectors, and tables astray":    func(d *about) { d.Vectors, d.Table, d.Pending = 0, Place{9, 1}, Place{9, 1} },
		"the best link":                    func(d *about) { d.Speed, d.Width = 7, 32 },
		"the longest VPD":                  func(d *about) { d.VPD = make([]byte, 32<<10) },
		"only a vendor's head":             func(d *about) { d.VendorSpecific = &VendorSpecific{4, &gateway{}} },
		"the vendor's most registers":      func(d *about) { d.VendorSpecific = &VendorSpecific{64, &gateway{}} },
		"the most virtual functions":       func(d *about) { d.VFs = &VFs{Count: 65535, BAR: 4096} },
		"the last class":                   func(d *about) { d.Class = 0xffffff },
	} {
		f := full
		f.BARs = append([]BAR(nil), full.BARs...)
		change(&f)
		if why := refused(func() { New(f) }); why != "" {
			t.Errorf("%s: %s", name, why)
		}
	}
}

func TestDescriptionsThatAreRefused(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*about)
		want   string
	}{
		"a class of 25 bits":           {func(d *about) { d.Class = 1 << 24 }, "class"},
		"a speed below 0":              {func(d *about) { d.Speed = -1 }, "speed -1"},
		"a speed of no generation":     {func(d *about) { d.Speed = 8 }, "speed 8"},
		"three lanes":                  {func(d *about) { d.Width = 3 }, "3 lanes"},
		"seven BARs":                   {func(d *about) { d.BARs = make([]BAR, 7) }, "7 BARs"},
		"a BAR of 3 KiB":               {func(d *about) { d.BARs[2].Size = 3 << 10 }, "BAR 2 has 3072 bytes"},
		"a BAR of 8 bytes":             {func(d *about) { d.BARs[2].Size = 8 }, "BAR 2 has 8 bytes"},
		"a BAR of 4 GiB and 32 bits":   {func(d *about) { d.BARs[2].Size = 4 << 30 }, "needs a Wide BAR"},
		"a BAR in a Wide one's second": {func(d *about) { d.BARs[1].Size = 4 << 10 }, "BAR 0 is Wide"},
		"a Wide BAR in the last":       {func(d *about) { d.BARs = append(make([]BAR, 5), BAR{16, true, false}) }, "BAR 5 is"},
		"fewer vectors than none":      {func(d *about) { d.Vectors = -1 }, "-1 vectors"},
		"2049 vectors":                 {func(d *about) { d.Vectors = 2049 }, "2049 vectors"},
		"a table in no BAR":            {func(d *about) { d.Table.BAR = 3 }, "Table is in BAR 3"},
		"a table below the BARs":       {func(d *about) { d.Table.BAR = -1 }, "Table is in BAR -1"},
		"bits in half a BAR":           {func(d *about) { d.Pending.BAR = 1 }, "Pending is in BAR 1"},
		"a table at 4":                 {func(d *about) { d.Table.Offset = 4 }, "Table is at 0x4"},
		"a table past the end":         {func(d *about) { d.Table = Place{2, 16<<10 - 64*16 + 8} }, "Table goes past"},
		"bits past the end":            {func(d *about) { d.Vectors, d.Pending.Offset = 65, 16<<10-8 }, "Pending goes past"},
		"bits in the table":            {func(d *about) { d.Table, d.Pending = Place{2, 0}, Place{2, 64*16 - 8} }, "overlap"},
		"a table in the bits":          {func(d *about) { d.Table, d.Pending = Place{2, 0}, Place{2, 0} }, "overlap"},
		"a long VPD":                   {func(d *about) { d.VPD = make([]byte, 32<<10+1) }, "VPD is too long"},
		"no room for a vendor's head":  {func(d *about) { d.VendorSpecific = &VendorSpecific{3, &gateway{}} }, "has 3 bytes"},
		"a vendor's 65th byte":         {func(d *about) { d.VendorSpecific = &VendorSpecific{65, &gateway{}} }, "65 bytes"},
		"nobody for the registers":     {func(d *about) { d.VendorSpecific = &VendorSpecific{Size: 8} }, "no Registers"},
		"no virtual functions":         {func(d *about) { d.VFs = &VFs{BAR: 4096} }, "0 virtual functions"},
		"65536 virtual functions":      {func(d *about) { d.VFs = &VFs{Count: 65536, BAR: 4096} }, "65536 virtual functions"},
		"virtual functions of 2 KiB":   {func(d *about) { d.VFs = &VFs{Count: 1, BAR: 2048} }, "2048 bytes"},
		"virtual functions of 5000":    {func(d *about) { d.VFs = &VFs{Count: 1, BAR: 5000} }, "5000 bytes"},
	} {
		f := full
		f.BARs = append([]BAR(nil), full.BARs...)
		c.change(&f)
		s := New(full)
		for by, do := range map[string]func(){"New": func() { New(f) }, "Describe": func() { s.Describe(f) }} {
			if why := refused(do); !strings.HasPrefix(why, "configspace: ") || !strings.Contains(why, c.want) {
				t.Errorf("%s by %s: %q, want %q in it", name, by, why, c.want)
			}
		}
	}
}

func TestVPDThatIsRefused(t *testing.T) {
	long := strings.Repeat("x", 255)
	many := make([]Field, 126)
	for i := range many {
		many[i] = Field{"V1", long}
	}
	for name, c := range map[string]struct {
		name   string
		fields []Field
		want   string
	}{
		"the longest value":           {"card", []Field{{"PN", long}}, ""},
		"a longer value":              {"card", []Field{{"PN", "1"}, {"SN", long + "x"}}, "field 1 of the VPD has a value"},
		"a key of one letter":         {"card", []Field{{"P", "1"}}, "field 0 of the VPD: a key has 2 bytes"},
		"a key of three":              {"card", []Field{{"PNN", "1"}}, "field 0 of the VPD: a key has 2 bytes"},
		"the key of the checksum":     {"card", []Field{{"RV", "1"}}, "is not RV"},
		"as many fields as fit":       {"card", many, ""},
		"one more":                    {"card", append(many, many...), "too long"},
		"a name that fills the space": {strings.Repeat("x", 32<<10-14), nil, ""},
		"a longer one":                {strings.Repeat("x", 32<<10-13), nil, "too long"},
	} {
		var b []byte
		why := refused(func() { b = VPD(c.name, c.fields) })
		if (why == "") != (c.want == "") || !strings.Contains(why, c.want) {
			t.Errorf("%s: %q, want %q", name, why, c.want)
		}
		if why == "" && refused(func() { New(Description{VPD: b}) }) != "" {
			t.Errorf("%s: New refuses the %d bytes that VPD made", name, len(b))
		}
	}
}
