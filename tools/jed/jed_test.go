// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"encoding/json"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

// The checksums of these were worked out apart from the program.
const (
	overTransmission = "before\r\n\x02One of ours*\r\nQF0024*\r\nF1*  \r\nL8 0110*\r\n\x030883\r\nbehind"
	overFuses        = "\x02x*QF90*\nF0* L0000 11001010 00001111 01100001 1011*\nC01D6*\x03"
)

const design = "\x02A design\n  of mine*\nNOTE DEVICE: xyz*\nN pins a:1 b:2*\nQP24*\nQF40*\nG0*\nF1*\nV0001 01*\nV0002 10*\n" +
	"L0000\n01010101\n11110000\n*\nL16 1111*\nL20 0000*\nL32 11110000*\nCFFFF*\nEH 0F*\n\x030000"

func TestChecksums(t *testing.T) {
	f, err := parse([]byte(overTransmission))
	if err != nil || f.Transmission.Is != "0883" || f.Transmission.wrong() || f.Transmission.Right == nil {
		t.Errorf("the transmission has %+v, %v", f.Transmission, err)
	}
	f, err = parse([]byte(overFuses))
	if err != nil || f.FuseSum.Is != "01D6" || f.FuseSum.wrong() || f.FuseSum.Right == nil || len(f.Damage) > 0 {
		t.Errorf("the fuses have %+v, %v, %v", f.FuseSum, f.Damage, err)
	}
	for _, in := range []string{overTransmission, overFuses} {
		if got := tooltest.OK(t, root(), "check", "--in", tooltest.File(t, []byte(in))); got != "" {
			t.Errorf("it prints %q", got)
		}
	}
	// The parity of a character does not count.
	parity := strings.Replace(overTransmission, "One", "O\xeee", 1)
	if f, _ = parse([]byte(parity)); f.Transmission.Is != "0883" {
		t.Errorf("with parity it has %s", f.Transmission.Is)
	}
}

func TestShow(t *testing.T) {
	in := tooltest.File(t, []byte(design))
	// The fuses are, eight by eight and the first in the lowest bit, aa 0f 0f ff 0f.
	want := `design: A design of mine
note: DEVICE: xyz
note: pins a:1 b:2
fuses: 40, 1 where they are not listed
  from 0 on: 24 in 4 rows of different lengths
  from 32 on: 8 in 1 row of 8
field QP: 24
field G: 0
field E: H 0F
test vectors: 2
fuse checksum: wrong, as it is 01D6, and the file says FFFF
transmission checksum: none, and it is `
	got := tooltest.OK(t, root(), "show", "--in", in)
	if !strings.HasPrefix(got, want) {
		t.Errorf("it prints\n%s\nwant\n%s", got, want)
	}
	var f file
	if err := json.Unmarshal([]byte(tooltest.OK(t, root(), "show", "--json", "--in", in)), &f); err != nil {
		t.Fatal(err)
	}
	if f.Fuses != 40 || *f.Default != 1 || !slices.Equal(f.Areas, []area{{0, 24, 4, 0}, {32, 8, 1, 8}}) || *f.FuseSum.Right ||
		f.Transmission.Right != nil || !slices.Equal(f.Notes, []string{"DEVICE: xyz", "pins a:1 b:2"}) {
		t.Errorf("as JSON it has %+v", f)
	}
	says := tooltest.Fails(t, 1, root(), "check", "--in", in)
	if !strings.Contains(says, "the fuse checksum is 01D6, and the file says FFFF") {
		t.Errorf("check says %q", says)
	}
	tooltest.Fails(t, 2, root(), "show", "--in", in+".none")
	tooltest.Fails(t, 1, root(), "show", "--in", tooltest.File(t, []byte("QF40*")))
}

func TestDamage(t *testing.T) {
	many := strings.Repeat("; a list of fuses does not begin with a number", 16) // and no more
	const noSum = "its transmission checksum has not four hexadecimal digits"
	for in, want := range map[string]string{
		"\x02x*QF8*L0 01010101*\x03":                         "",
		"\x02x*QF8*L0 01010101*":                             "it has no end, which is the character ETX",
		"\x02x*QF8*F0*L0 0101\x03":                           "its last field has no end",
		"\x02x*QF8*L0 0101*\x03":                             "4 fuses are not listed, and there is no default for them",
		"\x02x*L0 0101*\x03":                                 "it does not say how many fuses there are before it lists them",
		"\x02x*F0*L0 0101*QF4*\x03":                          "it does not say how many fuses there are before it lists them",
		"\x02\x03":                                           "it does not say how many fuses there are",
		"\x02x*V1 01*\x03":                                   "it does not say how many fuses there are",
		"\x02x*QF4*F0*\x031":                                 noSum,
		"\x02x*QF4*F0*\x03028x":                              noSum,
		"\x02x*QF4*F0*\x03behind":                            noSum,
		"\x02x*QF4*F0*\x03\r\n\x1a\x00":                      "",
		"\x02x*QF4*F0*\x030000":                              "",
		"\x02x*QF4*L0 01010*\x03":                            "the list of fuses at 0 goes past the last fuse",
		"\x02x*QF4*F0*L0 012*\x03":                           "the list of fuses at 0 has something else than 0 and 1",
		"\x02x*QF4*F0*Lx 01*\x03":                            "a list of fuses does not begin with a number",
		"\x02x*QF4*F0*QF5*\x03":                              "it says twice how many fuses there are",
		"\x02x*QF999999999*\x03":                             "the number of its fuses is not from 1 to 268435456",
		"\x02x*QF4*F2*L0 0101*\x03":                          "the default of its fuses is neither 0 nor 1",
		"\x02x*QF4*F0*C12*\x03":                              "the checksum of its fuses has not four hexadecimal digits",
		"\x02x*QF4*F0*" + strings.Repeat("Lx*", 99) + "\x03": many[2:] + "; there is more damage",
	} {
		f, err := parse([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(f.Damage, "; "); got != want {
			t.Errorf("%.40q: it says %q, want %q", in, got, want)
		}
		if want != "" {
			tooltest.Fails(t, 1, root(), "check", "--in", tooltest.File(t, []byte(in)))
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{overTransmission, overFuses, design} {
		f.Add([]byte(s))
	}
	large := regexp.MustCompile(`QF\s*[0-9]{7}`)
	f.Fuzz(func(t *testing.T, b []byte) {
		if large.Match(b) {
			return // it would take much memory each time
		}
		file, err := parse(b)
		if err != nil {
			return
		}
		if file.Fuses < 0 || file.Fuses > maxFuses || len(file.bits) != (file.Fuses+7)/8 {
			t.Fatalf("it has %d fuses in %d bytes", file.Fuses, len(file.bits))
		}
		if err := file.write(io.Discard); err != nil {
			t.Fatal(err)
		}
	})
}

func TestInterrupted(t *testing.T) {
	in := tooltest.File(t, []byte(overFuses))
	tooltest.Interrupted(t, root, filepath.Dir(in), "show", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "check", "--in", in)
}
