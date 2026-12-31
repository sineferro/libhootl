// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"slices"
	"strings"
	"testing"
)

func textsAt(text string, spans []Span) []string {
	var out []string
	for _, s := range spans {
		out = append(out, text[s.Start:s.End])
	}
	return out
}

// Find says where a secret stands, in what form, and joins those that overlap.
func TestScrubFind(t *testing.T) {
	var none Scrub
	if got := none.Find("fake-pass"); got != nil {
		t.Errorf("without a secret it finds %v", got)
	}
	var s Scrub
	s.Add(`fake"pass`)
	s.Add("abab")
	text := `{"a": "fake\"pass", "b": "fake%22pass <redacted:4>", "c": "ZmFrZSJwYXNz"} abababab fake`
	want := []string{`fake\"pass`, "fake%22pass", "ZmFrZSJwYXNz", "abababab"}
	got := s.Find(text)
	if !slices.Equal(textsAt(text, got), want) {
		t.Errorf("found %q, want %q", textsAt(text, got), want)
	}
	if got[0] != (Span{7, 17}) {
		t.Errorf("the first is at %v", got[0])
	}
}

// A secret known by its digest is found before the place that gives it away too.
func TestScrubFindRecalled(t *testing.T) {
	const token = "tokEarlier7f3aQZ"
	key := NewKey("fake-pass", []byte("salt"))
	var s Scrub
	s.Recall(key, []Digest{key.Digest(token)})
	text := `{"A":"x` + token + `","B":"` + token + `"}`
	if got := textsAt(text, s.Find(text)); !slices.Equal(got, []string{token, token}) {
		t.Errorf("found %q", got)
	}
}

func TestCommonFind(t *testing.T) {
	c := Common{Keep: []string{"UserName"}}
	if got := c.Find("admin"); got != nil {
		t.Errorf("without a secret it finds %v", got)
	}
	c.Add("admin")
	text := `{"UserName": "admin", "Note": "admin of <redacted:5>, administrator", "At": "/Accounts/admin", "admin": "admin"}`
	first, last := strings.Index(text, "admin of"), strings.LastIndex(text, "admin")
	if got := c.Find(text); !slices.Equal(got, []Span{{first, first + 5}, {last, last + 5}}) {
		t.Errorf("found %v of %q, want those at %d and %d", got, textsAt(text, got), first, last)
	}
}

func TestRedactSpans(t *testing.T) {
	for _, c := range []struct {
		text  string
		spans []Span
		want  string
	}{
		{"abc", nil, "abc"}, {"abcdef", []Span{{0, 2}, {2, 3}, {5, 6}}, "<redacted:2><redacted:1>de<redacted:1>"},
		{"abc", []Span{{0, 3}}, "<redacted:3>"},
	} {
		if got := redactSpans(c.text, c.spans); got != c.want {
			t.Errorf("%q without %v is %q, want %q", c.text, c.spans, got, c.want)
		}
	}
}

var keyCases = []struct {
	name, text string
	want       []string
}{
	{"a key in a line", "x " + pemKey + " y", []string{pemKey}},
	{"two keys", pemKey + "\n" + pemKey, []string{pemKey, pemKey}},
	{"a key with a kind", "-----BEGIN EC PRIVATE KEY-----\nAAAA\n-----END EC PRIVATE KEY-----.",
		[]string{"-----BEGIN EC PRIVATE KEY-----\nAAAA\n-----END EC PRIVATE KEY-----"}},
	{"a key cut off", "log: -----BEGIN PRIVATE KEY-----\nAAAA", []string{"-----BEGIN PRIVATE KEY-----\nAAAA"}},
	{"an end of another kind", "-----BEGIN PRIVATE KEY-----\nAA\n-----END EC PRIVATE KEY----- z",
		[]string{"-----BEGIN PRIVATE KEY-----\nAA\n-----END EC PRIVATE KEY----- z"}},
	{"a key after a certificate", "-----BEGIN CERTIFICATE-----\nAA\n-----END CERTIFICATE-----\n" + pemKey, []string{pemKey}},
	{"a key within the line of another BEGIN", "-----BEGIN x" + pemKey, []string{pemKey}},
	{"a line with its breaks escaped", `"-----BEGIN PRIVATE KEY-----\nAA\n-----END PRIVATE KEY-----\n"`,
		[]string{`-----BEGIN PRIVATE KEY-----\nAA\n-----END PRIVATE KEY-----`}},
	{"a public key", "-----BEGIN PUBLIC KEY-----\nAA\n-----END PUBLIC KEY-----", nil},
	{"the words alone", "a PRIVATE KEY----- of -----BEGIN ", nil},
	{"a label over two lines", "-----BEGIN \nPRIVATE KEY-----", nil},
}

const pemKey = "-----BEGIN PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEIJ1h\n-----END PRIVATE KEY-----"

func TestPrivateKeys(t *testing.T) {
	for _, c := range keyCases {
		if got := textsAt(c.text, PrivateKeys(c.text)); !slices.Equal(got, c.want) {
			t.Errorf("%s: found %q, want %q", c.name, got, c.want)
		}
	}
}

// No BEGIN line of a key is left outside of what is found, and the places are in order and apart.
func FuzzPrivateKeys(f *testing.F) {
	for _, c := range keyCases {
		f.Add(c.text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		last := 0
		for _, s := range PrivateKeys(text) {
			if s.Start < last || s.End <= s.Start || s.End > len(text) {
				t.Fatalf("%v after %d in %q", s, last, text)
			}
			if strings.Contains(text[last:s.Start], "-----BEGIN PRIVATE KEY-----") {
				t.Fatalf("a key before %v is passed over in %q", s, text)
			}
			last = s.End
		}
		if strings.Contains(text[last:], "-----BEGIN PRIVATE KEY-----") {
			t.Fatalf("a key after %d is passed over in %q", last, text)
		}
	})
}
