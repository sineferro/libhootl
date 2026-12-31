// SPDX-License-Identifier: BSD-3-Clause

package replace_test

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/hwid"
	"github.com/sineferro/libhootl/redact/replace"
)

var (
	stand  = []string{"XKD4M1T0093", "alpha-host", "0a11225a3344", "00112233445546778899aabbccddeeff", "1-0"}
	others = []string{"Q/7 & \"x\"", "b", "0e44550a0b0c", "ffeeddccbbaa4998a7b6655443322110", "Zz-longer-than-it-was-9"}
)

// marker finds the values without changing them.
func marker(t testing.TB) *replace.Replacer {
	t.Helper()
	number := func(v string) replace.Value { return replace.Number("number", hwid.Digits(v), hwid.Digits(v)) }
	r, err := replace.New([]replace.Value{replace.Text("serial", stand[0], stand[0]), replace.Text("name", stand[1], stand[1]),
		number(stand[2]), number(stand[3]), replace.Text("short", stand[4], stand[4])},
		replace.Options{Logins: func(string) []replace.Match { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func at(list []string) func(int) string { return func(i int) string { return list[i] } }

func TestRefill(t *testing.T) {
	r := marker(t)
	for _, c := range []struct{ name, in, want string }{
		{"text", "unit XKD4M1T0093 (xkd4m1t0093)", `unit Q/7 & "x" (q/7 & "x")`},
		{"path", "/x/XKD4M1T0093/y?h=alpha%2Dhost", "/x/Q/7 & \"x\"/y?h=b"},
		{"escaped path", "/x/0a%3A11%3A22%3A5a%3A33%3A44", "/x/0e%3A44%3A55%3A0a%3A0b%3A0c"},
		{"number", "0A-11-22-5A-33-44 0a1122fffe5a3344 0811:22ff:fe5a:3344",
			"0E-44-55-0A-0B-0C 0e4455fffe0a0b0c 0c44:55ff:fe0a:0b0c"},
		{"base64", "data " + in64("on alpha-host, XKD4M1T0093") + ";", "data " + in64(`on b, Q/7 & "x"`) + ";"},
		{"base64 twice", in64("in " + in64("[alpha-host]") + " alpha-host"), in64("in " + in64("[b]") + " b")},
		{"none", "nothing 0a11", "nothing 0a11"},
	} {
		t.Run(c.name, func(t *testing.T) {
			marked := r.Text(c.in)
			if marked.Text != c.in {
				t.Fatalf("marking changed it to %q", marked.Text)
			}
			got, places, err := replace.Refill(c.in, marked.Replaced, at(stand), at(others))
			if err != nil || got != c.want {
				t.Fatalf("became %q (%v), want %q", got, err, c.want)
			}
			if back, _, err := replace.Refill(got, places, at(others), at(stand)); err != nil || back != c.in {
				t.Errorf("went back to %q (%v), want %q", back, err, c.in)
			}
		})
	}
}

func TestRefillRefuses(t *testing.T) {
	const in = "unit XKD4M1T0093 at 0a:11:22:5a:33:44"
	coded := in64("on alpha-host")
	r := marker(t)
	marked, inCode := r.Text(in).Replaced, r.Text(coded).Replaced
	short := slices.Clone(others)
	short[2] = "0e44"
	for _, c := range []struct {
		name   string
		in     string
		places []replace.Found
		now    []string
		want   error
	}{
		{"another text", "unit XKD4M1T0094 at 0a:11:22:5a:33:44", marked, others, replace.ErrPlace},
		{"a text cut off", in[:20], marked, others, replace.ErrPlace},
		{"places out of order", in, []replace.Found{marked[1], marked[0]}, others, replace.ErrPlace},
		{"base64 of another text", in64("on alpha-hose"), inCode, others, replace.ErrPlace},
		{"no base64", "??" + coded[2:], inCode, others, replace.ErrPlace},
		{"a number of other digits", in, marked, short, replace.ErrValue},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, _, err := replace.Refill(c.in, c.places, at(stand), at(c.now)); !errors.Is(err, c.want) || got != "" {
				t.Errorf("gave %q and %v, want %v", got, err, c.want)
			}
		})
	}
}

// Whatever stands around the values, filling them again does what replacing them does, and goes back byte for byte.
func TestRefillIsReplacing(t *testing.T) {
	r := marker(t)
	other, err := replace.New([]replace.Value{replace.Text("serial", stand[0], "KK81-x"), replace.Text("name", stand[1], "beta"),
		replace.Number("number", hwid.Digits(stand[2]), hwid.Digits(others[2])),
		replace.Number("number", hwid.Digits(stand[3]), hwid.Digits(others[3])), replace.Text("short", stand[4], "7")},
		replace.Options{Logins: func(string) []replace.Match { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	values := []string{"KK81-x", "beta", others[2], others[3], "7"}
	ways := plantedValues()[3].ways
	around, rng := wraps(), rand.New(rand.NewPCG(11, 3))
	for range 4000 {
		var text strings.Builder
		for range 1 + rng.IntN(5) {
			v := stand[rng.IntN(len(stand))]
			if v == stand[2] {
				v = ways[rng.IntN(len(ways))](v)
			}
			text.WriteString(around[rng.IntN(len(around))](v) + " ")
		}
		in := text.String()
		marked := r.Text(in)
		got, places, err := replace.Refill(in, marked.Replaced, at(stand), at(values))
		if want := other.Text(in).Text; err != nil || marked.Text != in || got != want {
			t.Fatalf("%q became %q (%v), want %q", in, got, err, want)
		}
		if back, _, err := replace.Refill(got, places, at(values), at(stand)); err != nil || back != in {
			t.Fatalf("%q went back to %q (%v), want %q", got, back, err, in)
		}
	}
}

func FuzzRefill(f *testing.F) {
	for _, s := range []string{"", "XKD4M1T0093 xkd4m1t0093", "/x/alpha%2Dhost%2f0A%3a11%3a22%3a5a%3a33%3a44?q=1-0+a",
		in64("a " + in64("b alpha-host")), `\"XKD4M1T0093\\n\u002d1-0`, "&lt;1-0&gt; 0a1122fffe5a3344",
		"&lt1-0 ;0", "alpha-host1-0"} {
		f.Add(s)
	}
	r := marker(f)
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 4096 {
			return
		}
		marked := r.Text(text)
		if marked.Text != text {
			return // a private key is hidden, or a value is spelled in a way that no Form writes
		}
		got, places, err := replace.Refill(text, marked.Replaced, at(stand), at(others))
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if back, _, err := replace.Refill(got, places, at(others), at(stand)); err != nil || back != text {
			t.Fatalf("%q became %q and went back to %q (%v)", text, got, back, err)
		}
	})
}

// What was hidden stays so, and a place that no escape can stand at is refused.
func TestRefillHidden(t *testing.T) {
	r, err := replace.New([]replace.Value{replace.Text("serial", "RVB2K9Q7741", stand[0]),
		replace.Secret("password", "rv-Swordfish9")}, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	const url = "http://bob:hunter2x9@h/ on RVB2K9Q7741"
	marked := r.Text(url + " " + in64(url))
	got, _, err := replace.Refill(marked.Text, marked.Replaced, at(stand), at(others))
	if want := strings.ReplaceAll(marked.Text, stand[0], others[0]); err != nil || got == marked.Text ||
		got[:strings.LastIndexByte(got, ' ')] != want[:strings.LastIndexByte(want, ' ')] {
		t.Errorf("became %q (%v)", got, err)
	}
	places := r.Text(in64("on RVB2K9Q7741")).Replaced
	places[0].In.Escapes = []replace.Escape{{Code: 9}}
	if _, _, err := replace.Refill(in64("on "+stand[0]), places, at(stand), at(others)); !errors.Is(err, replace.ErrPlace) {
		t.Errorf("an escape of no known code gave %v", err)
	}
}
