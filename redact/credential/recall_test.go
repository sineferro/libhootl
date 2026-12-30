// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
)

// TestRecall pins that a scrub recalls a form of an earlier token where it meets it whole, as a JSON string's value,
// escaped or not, or as a value it is given, and from then on wherever it meets it, the same however a body is
// read, a Reader from there on alone; and never a form met only within a longer string, under another key, or
// whose MAC does not agree.
func TestRecall(t *testing.T) {
	const token = "tokEarlier7f3aQZ"
	b64 := base64.StdEncoding.EncodeToString([]byte(token))
	salt := []byte("a capture's salt, thirty-two b!!")
	key := NewKey("fake-pass", salt)
	recalling := func(k Key, ds []Digest) *Scrub {
		var s Scrub
		s.Recall(k, ds)
		return &s
	}
	hexed := hex.EncodeToString([]byte(token))
	body := `{"A":"x` + token + `","B":"` + token + `","C":"` + b64 + `","D":"` + token + `y","E":"x` + hexed + `"}`
	want := `{"A":"x` + token + `","B":"` + Redaction(len(token)) + `","C":"` + Redaction(len(b64)) +
		`","D":"` + Redaction(len(token)) + `y","E":"x` + Redaction(len(hexed)) + `"}`
	t.Run("from where it is met whole on, however much of a long body each read gives", func(t *testing.T) {
		long := strings.Repeat("0", 142) + `"00"` + strings.Repeat("0", 3) // "00" is the hex form of a NUL
		want := strings.Repeat("0", 142) + `"` + Redaction(2) + `"` + Redaction(3)
		for _, step := range []int{1, 2, 7, 64, 145, 1000} {
			s := recalling(key, []Digest{key.Digest("\x00")})
			got, again, err := firstPass(s.Reader(&chunked{b: []byte(long), step: step}))
			if err != nil || !again || string(got) != want {
				t.Errorf("read %d bytes at a time: %q (%v), want %q", step, got, err, want)
			}
		}
	})
	t.Run("not a quote a run of backslashes a read cut through escapes", func(t *testing.T) {
		// Reads here end at offsets 39 and 78. Seven, 101 (past a whole read) or one backslash escapes the quote
		// after it, whatever ran up to the read before; "0" there is within a longer string.
		for _, body := range []string{
			strings.Repeat("a", 31) + `"` + strings.Repeat(`\`, 7) + `"0"` + strings.Repeat("0", 40),
			strings.Repeat("a", 31) + `"` + strings.Repeat(`\`, 101) + `"0"` + strings.Repeat("0", 40),
			strings.Repeat("a", 31) + `"` + strings.Repeat(`\`, 7) + strings.Repeat("a", 38) + `\"0"` + strings.Repeat("0", 40),
		} {
			for step := range 40 {
				s := recalling(key, []Digest{key.Digest("0")})
				got, err := io.ReadAll(s.Reader(&chunked{b: []byte(body), step: step + 1}))
				if err != nil || string(got) != body {
					t.Errorf("%q read %d bytes at a time: %q (%v), want it as it was", body, step+1, got, err)
					break
				}
			}
		}
	})
	t.Run("from the value's first byte, not its quote", func(t *testing.T) {
		const quoting = `"\` // its own form starts at the quote that opens its escaped value
		body := `{"A":"\"\\"}`
		got, again, err := firstPass(recalling(key, []Digest{key.Digest(quoting)}).Reader(strings.NewReader(body)))
		if err != nil || !again || string(got) != `{"A":"`+Redaction(4)+`"}` {
			t.Errorf("read %s: %s (%v)", body, got, err)
		}
		// Read again, the quote before the redaction is the form's first byte, the redaction standing for the rest.
		if got := recalling(key, []Digest{key.Digest(quoting)}).String(body); got != `{"A":`+Redaction(5)+`"}` {
			t.Errorf("String(%s) = %s", body, got)
		}
	})
	t.Run("a form met whole, then wherever met, read whole or a byte at a time", func(t *testing.T) {
		for _, r := range []func(string) io.Reader{
			func(v string) io.Reader { return strings.NewReader(v) },
			func(v string) io.Reader { return iotest.OneByteReader(strings.NewReader(v)) },
		} {
			got, again, err := firstPass(recalling(key, []Digest{key.Digest(token)}).Reader(r(body)))
			if err != nil || !again || string(got) != want {
				t.Errorf("read %q (%v), want %q", got, err, want)
			}
		}
	})
	t.Run("a value written with escapes", func(t *testing.T) {
		escaped := `"` + `\u0074\u006f` + token[2:] + `"` // of a length no form has
		if got := recalling(key, []Digest{key.Digest(token)}).String(escaped); got != `"`+Redaction(len(escaped)-2)+`"` {
			t.Errorf("String(%s) = %s", escaped, got)
		}
	})
	t.Run("a value in another form, up to two deep, and then in every form", func(t *testing.T) {
		const token = "t+k/Ear?~er <7f3>~a" // of whose base64 a part is not letters or digits
		b64 := base64Of(token)
		for name, c := range map[string]struct {
			written string
			known   bool
		}{
			"HTML":                    {html.EscapeString(token), true},
			"HTML in JSON":            {goJSON(html.EscapeString(token)), true},
			"HTML twice in JSON":      {goJSON(html.EscapeString(html.EscapeString(token))), true},
			"a query":                 {url.QueryEscape(token), true},
			"a path":                  {strings.ReplaceAll(url.PathEscape(token), "%2B", "+"), true},
			"a query in a query":      {url.QueryEscape(url.QueryEscape(token)), true},
			"hex":                     {hex.EncodeToString([]byte(token)), true},
			"hex in capitals":         {strings.ToUpper(hex.EncodeToString([]byte(token))), true},
			"base64":                  {b64, true},
			"base64 for URLs":         {base64.URLEncoding.EncodeToString([]byte(token)), true},
			"base64 without padding":  {strings.TrimRight(b64, "="), true},
			"base64 in a query":       {url.QueryEscape(b64), true},
			"a query in base64":       {base64Of(url.QueryEscape(token)), true},
			"HTML by a name it lacks": {strings.ReplaceAll(token, "+", "&plus;"), true},
			"three deep":              {base64Of(base64Of(b64)), false},
			"beside a user":           {"https://root:" + url.PathEscape(token) + "@host", false},
		} {
			body := `{"A":"` + c.written + `","B":"x` + html.EscapeString(token) + `"}`
			want := body
			if c.known {
				want = `{"A":"` + Redaction(len(c.written)) + `","B":"x` + Redaction(len(html.EscapeString(token))) + `"}`
			}
			if got := recalling(key, []Digest{key.Digest(token)}).String(body); got != want {
				t.Errorf("%s: String(%s) = %s, want %s", name, body, got, want)
			}
		}
		s := recalling(key, []Digest{key.Digest(token)})
		s.RecallValue(url.QueryEscape(b64))
		if got := s.String(token); got != Redaction(len(token)) {
			t.Errorf("after RecallValue of a query's base64, String = %q", got)
		}
	})
	t.Run("a value given whole", func(t *testing.T) {
		s := recalling(key, []Digest{key.Digest(token)})
		s.RecallValue("/Sessions/" + token)
		if got := s.String(token); got != token {
			t.Errorf("a longer value recalled the token: %q", got)
		}
		s.RecallValue(token)
		if got := s.String("/Sessions/" + token); got != "/Sessions/"+Redaction(len(token)) {
			t.Errorf("String = %q", got)
		}
	})
	t.Run("not a form met only within a longer string", func(t *testing.T) {
		within := `{"A":"x\"` + token + `","D":"` + token + `y"}`
		if got := recalling(key, []Digest{key.Digest(token)}).String(within); got != within {
			t.Errorf("String = %q, want it as it was", got)
		}
	})
	t.Run("nothing under another key, of another secret, or whose MAC does not agree", func(t *testing.T) {
		flipped := key.Digest(token)
		flipped.MAC[0] ^= 1
		for _, s := range []*Scrub{recalling(NewKey("other-pass", salt), []Digest{key.Digest(token)}),
			recalling(NewKey("fake-pass", []byte("another salt")), []Digest{key.Digest(token)}),
			recalling(key, []Digest{key.Digest("zzzUnrelated0000")}), recalling(key, []Digest{flipped})} {
			if got := s.String(body); got != body {
				t.Errorf("String = %q, want it as it was", got)
			}
		}
	})
	t.Run("two secrets of one length, each by its own digest", func(t *testing.T) {
		const other = "tokAnother9c1bXW"
		s := recalling(key, []Digest{key.Digest(token), key.Digest(other)})
		for _, v := range []string{other, token} {
			if got, want := s.String(`{"A":"`+v+`"}`), `{"A":"`+Redaction(len(v))+`"}`; got != want {
				t.Errorf("String = %s, want %s", got, want)
			}
		}
	})
	t.Run("matching only the digest's form", func(t *testing.T) {
		d := key.Digest(token)
		if !key.Matches(d, token) || key.Matches(d, token[1:]+"x") || NewKey("other", salt).Matches(d, token) {
			t.Error("Matches confirms another value, or not the one")
		}
	})
}

// A caller that does not say how the text ends gets no start of a secret.
func TestAgainWithoutEnd(t *testing.T) {
	key := NewKey("fake-pass", []byte("salt"))
	var s Scrub
	s.Recall(key, []Digest{key.Digest("tok-0123456789abcdef")})
	r := s.Reader(strings.NewReader("tok-0123"))
	for end, want := range map[End]string{0: "", Cut: "", Whole: "tok-0123"} {
		if got, err := io.ReadAll(r.Again(strings.NewReader("tok-0123"), end)); err != nil || string(got) != want {
			t.Errorf("%d gives %q, %v, want %q", end, got, err, want)
		}
	}
}

// TestAgain pins that a body a form was recalled in, read again, has the form replaced from its start too, the same
// however either reading reads; that the second reading keeps each redaction whole, a marker-shaped text that is
// none taken as text, and recalls nothing; and that a secret a redaction took part of keeps the rest.
func TestAgain(t *testing.T) {
	key := NewKey("fake-pass", []byte("a capture's salt, thirty-two b!!"))
	const token = "tok-0123456789abcdef"
	twice := func(s *Scrub, body string, step int) (string, bool) {
		r := s.Reader(&chunked{b: []byte(body), step: step})
		once, needed, err := firstPass(r)
		if err != nil {
			t.Fatal(err)
		}
		again, err := io.ReadAll(s.again(&chunked{b: once, step: step}, Whole))
		if err != nil {
			t.Fatal(err)
		}
		return string(again), needed
	}
	t.Run("a link before the value recalled, however read", func(t *testing.T) {
		body := `{"Next":{"@odata.id":"/redfish/v1/Echo/` + token + `"},"Description":"` + token + `"}`
		want := `{"Next":{"@odata.id":"/redfish/v1/Echo/` + Redaction(len(token)) + `"},"Description":"` +
			Redaction(len(token)) + `"}`
		for step := range 120 {
			var s Scrub
			s.Recall(key, []Digest{key.Digest(token)})
			if got, recalled := twice(&s, body, step+1); got != want || !recalled {
				t.Errorf("read %d bytes at a time: %q, recalled %t; want %q", step+1, got, recalled, want)
			}
		}
	})
	t.Run("redactions kept whole, a text shaped like one is none, however read", func(t *testing.T) {
		var s Scrub
		s.Add("act")
		body := "a <redacted:9> <redacted:x> act"
		want := "a <redacted:9> <red" + Redaction(3) + "ed:x> " + Redaction(3)
		for step := range 20 {
			if got, _ := io.ReadAll(s.again(&chunked{b: []byte(body), step: step + 1}, Whole)); string(got) != want {
				t.Errorf("read %d bytes at a time: %q, want %q", step+1, got, want)
			}
		}
	})
	t.Run("redactions kept whole across reads, a long one's union ending at one", func(t *testing.T) {
		var s Scrub
		s.Add("act")
		body := strings.Repeat("x ", 40) + strings.Repeat("<redacted:9> act ", 12)
		want := strings.ReplaceAll(body, " act ", " "+Redaction(3)+" ")
		for step := range 40 {
			if got, _ := io.ReadAll(s.again(&chunked{b: []byte(body), step: step + 1}, Whole)); string(got) != want {
				t.Errorf("read %d bytes at a time: %q, want %q", step+1, got, want)
				break
			}
		}
		// A union past a span's bound is redacted in parts, held over reads; what follows a redaction is its own.
		var a Scrub
		a.Add("aa")
		long := strings.Repeat("a", 128004) + "<redacted:1>aaab"
		got, _ := io.ReadAll(a.again(&chunked{b: []byte(long), step: 1000}, Whole))
		if !strings.HasSuffix(string(got), "<redacted:1>"+Redaction(3)+"b") {
			t.Errorf("a union past its span's bound before a redaction: ...%q", got[max(0, len(got)-60):])
		}
	})
	t.Run("recalling nothing", func(t *testing.T) {
		var s Scrub
		s.Recall(key, []Digest{key.Digest(token)})
		body := `{"A":"` + token + `"}`
		if got, _ := io.ReadAll(s.again(strings.NewReader(body), Whole)); string(got) != body || s.String(body) == body {
			t.Errorf("read again: %q, want it as it was, and still recalled after", got)
		}
	})
	t.Run("the rest of a secret a redaction took part of, however read", func(t *testing.T) {
		const other = "bcXYZ0123456789ab"
		body := "abc" + other[2:] + ` "` + other + `"`
		want := Redaction(3+len(other)-2) + ` "` + Redaction(len(other)) + `"`
		for step := range 60 {
			var s Scrub
			s.Add("abc")
			s.Recall(key, []Digest{key.Digest(other)})
			if got, _ := twice(&s, body, step+1); got != want {
				t.Errorf("read %d bytes at a time: %q, want %q", step+1, got, want)
			}
		}
		var s Scrub
		s.Add("abc")
		s.Recall(key, []Digest{key.Digest(other)})
		if got := s.String(body); got != want {
			t.Errorf("String = %q, want %q", got, want)
		}
	})
	t.Run("a redaction stands for as many bytes as it says, of any value, and takes what it touches", func(t *testing.T) {
		const form = "abcdefghijklmnopq"
		big := strconv.Itoa(math.MaxInt)
		for _, c := range []struct{ name, body, want string }{
			{"its head in one", "<redacted:2>cdefghijklmnopq.", Redaction(17) + "."},
			{"its head longer than one", "<redacted:1>cdefghijklmnopq.", "<redacted:1>cdefghijklmnopq."},
			{"its head in a longer one", "<redacted:9>cdefghijklmnopq.", Redaction(24) + "."},
			{"either side of one", ".abc<redacted:3>ghijklmnopq.", "." + Redaction(17) + "."},
			{"either side of one too long", ".abc<redacted:4>ghijklmnopq.", ".abc<redacted:4>ghijklmnopq."},
			{"across two", ".ab<redacted:2>ef<redacted:3>jklmnopq.", "." + Redaction(17) + "."},
			{"its tail in one at the end", ".abcdefghijklmn<redacted:5>", "." + Redaction(19)},
			{"its tail filling one", ".abcdefghijklmn<redacted:3>.", "." + Redaction(17) + "."},
			{"one of none standing for one", ".abcdefgh<redacted:0>jklmnopq.", "." + Redaction(17) + "."},
			{"two of the most", "<redacted:" + big + "><redacted:" + big + ">bcdefghijklmnopq.",
				"<redacted:" + big + "><redacted:" + big + ">."},
			{"its rest touching another secret", "<redacted:2>cdefghijklmnopqWXYZ", Redaction(17) + Redaction(4)},
			{"its rest overlapping another secret", "<redacted:2>cdefghijklmnopqrs", Redaction(19)},
			{"two apart, each its own", "<redacted:2>cdefghijklmnopq<redacted:2>cdefghijklmnopq",
				Redaction(17) + Redaction(17)},
		} {
			for step := range 40 {
				var s Scrub
				s.Add("WXYZ")
				s.Add("pqrs")
				s.Recall(key, []Digest{key.Digest(form)})
				s.RecallValue(form)
				if got, _ := io.ReadAll(s.again(&chunked{b: []byte(c.body), step: step + 1}, Whole)); string(got) != c.want {
					t.Errorf("%s, read %d bytes at a time: %q, want %q", c.name, step+1, got, c.want)
					break
				}
			}
		}
	})
	t.Run("a redaction's fragments wherever the reads fall", func(t *testing.T) {
		form := strings.Repeat("abcdefghij", 6)
		var s Scrub
		s.Recall(key, []Digest{key.Digest(form)})
		s.RecallValue(form)
		for pad := 4150; pad < 4350; pad++ { // about where the first read-ahead, twice the longest it may hold, ends
			body := strings.Repeat("x", pad) + "." + form[:3] + "<redacted:3>" + form[6:] + "." + strings.Repeat("y", pad)
			want := strings.Repeat("x", pad) + "." + Redaction(len(form)) + "." + strings.Repeat("y", pad)
			for _, step := range []int{1, 64} {
				if got, _ := io.ReadAll(s.again(&chunked{b: []byte(body), step: step}, Whole)); string(got) != want {
					t.Fatalf("after %d bytes, read %d at a time: ...%q", pad, step, got[pad-4:min(len(got), pad+80)])
				}
			}
		}
	})
	t.Run("a cut within a form met whole after it keeps none of it, and all but what a form could be", func(t *testing.T) {
		body := `{"D":"` + strings.Repeat("x", 800) + `","Next":{"@odata.id":"/redfish/v1/Echo/` + token +
			`"},"Description":"` + token + `"}`
		var s Scrub
		s.Recall(key, []Digest{key.Digest(token)})
		once, _ := io.ReadAll(s.Reader(strings.NewReader(body)))
		want := strings.ReplaceAll(body, token, Redaction(len(token)))
		at := strings.Index(string(once), token)
		for _, cut := range []int{at + 1, at + 6, at + len(token) - 1} {
			for step := range 20 {
				got, _ := io.ReadAll(s.again(&chunked{b: once[:cut], step: step + 1}, Cut))
				// What the cut leaves undecided is no more than a form could stand for, as escaped as it may be.
				if !strings.HasPrefix(want, string(got)) || len(got) < cut-s.wildest-s.forms.longest-maxMarker {
					t.Errorf("cut %d bytes in, read %d at a time: %q", cut-at, step+1, got)
					break
				}
			}
			// Again takes the cut for the body's end, so the form's start before it is no form.
			got, _ := io.ReadAll(s.again(strings.NewReader(string(once[:cut])), Whole))
			if !strings.Contains(string(got), token[:cut-at]) {
				t.Errorf("cut %d bytes in, Again kept %q, want the start it cannot tell", cut-at, got)
			}
		}
	})
	t.Run("a recalled secret in any spelling, a redaction amid it", func(t *testing.T) {
		var s Scrub
		s.Recall(key, []Digest{key.Digest(`ab"cd&ef<ghij`)})
		s.RecallValue(`ab"cd&ef<ghij`)
		for body, want := range map[string]string{
			`x ab&#34;c<redacted:3>mp;ef\u003cghij y`: "x " + Redaction(8+3+15) + " y", // the redaction stands for d&a
			`x ab%2<redacted:5>f%3Cghij y`:            "x " + Redaction(4+5+8) + " y",
			`x ab%2<redacted:7>f%3Cghij y`:            "x " + Redaction(4+7+8) + " y", // for 2cd%26e
			`x ab%2<redacted:4>f%3Cghij y`:            `x ab%2<redacted:4>f%3Cghij y`,
			`x ab\"cd<redacted:8>`:                    "x " + Redaction(6+8),
			`x ab\"cd<redacted:7>`:                    `x ab\"cd<redacted:7>`,
			`<redacted:9>&lt;ghij y`:                  Redaction(9+8) + " y",
		} {
			for step := range 20 {
				if got, _ := io.ReadAll(s.again(&chunked{b: []byte(body), step: step + 1}, Whole)); string(got) != want {
					t.Errorf("%q read %d bytes at a time: %q, want %q", body, step+1, got, want)
					break
				}
			}
		}
	})
	t.Run("a secret held from the start takes no redaction's bytes", func(t *testing.T) {
		var s Scrub
		s.Add("abcdefghijklmnopq")
		body := "<redacted:2>cdefghijklmnopq."
		if got, _ := io.ReadAll(s.again(strings.NewReader(body), Whole)); string(got) != body {
			t.Errorf("read again: %q, want it as it was", got)
		}
	})
}

// FuzzRecall holds that a scrub recalling a token's digests reads a body, read again when it recalled a form, as
// String gives it, whatever the reads, as a naive reading gives it; that a further reading changes nothing, nor
// does one of a body nothing was recalled in; that a reading cut short, read again as cut, is a start of the body
// String gives; and that digests under another key change nothing.
func FuzzRecall(f *testing.F) {
	f.Add("stub-session-token-1", "", []byte(`{"T":"stub-session-token-1","U":"/S/stub-session-token-1"}`), uint8(3), uint16(3))
	f.Add("abab", "", []byte("abababab"), uint8(0), uint16(0))
	f.Add("x", "", []byte(""), uint8(1), uint16(1))
	f.Add("QpXyZ-kw", "", []byte(`{"T":"QpXyZ-kw","U":"/S/QpXyZ-kw"}`), uint8(2), uint16(2))
	f.Add("t1", "", []byte(`{"A":"t\u0031","B":"\"t1","C":"dDE="}`), uint8(4), uint16(4))
	f.Add("t1", "", []byte(`{"A":"t1","B":"xdDE="}`), uint8(5), uint16(5))
	f.Add("\x00", "", []byte(strings.Repeat("0", 142)+`"00"`), uint8(0x90), uint16(0x90))
	f.Add("0", "", []byte("0"+strings.Repeat(`\"`, 17)+`0\"\"0`+"1"+strings.Repeat("0", 33)), uint8(104), uint16(104))
	f.Add("0", "", []byte(strings.Repeat("a", 31)+`"`+strings.Repeat(`\`, 7)+`"0"`+strings.Repeat("0", 40)), uint8(0),
		uint16(0))
	f.Add("bcXYZ0123456789ab", "abc", []byte(`abcXYZ0123456789ab "bcXYZ0123456789ab"`), uint8(2), uint16(2))
	f.Add("abcdefghijklmnopq", "cd", []byte(`ab<redacted:1>ef`+"gh"+`<redacted:0>jklmnopq "abcdefghijklmnopq"`), uint8(6),
		uint16(6))
	f.Add("abcdefghijklmnopq", "hij", []byte(`abcdefg<redacted:2>hijklmnopq "abcdefghijklmnopq" <redacted:0>pq`), uint8(1),
		uint16(1))
	key, other := NewKey("fake-pass", []byte("salt")), NewKey("fake-pass", []byte("other salt"))
	f.Fuzz(func(t *testing.T, token, pw string, body []byte, step uint8, at uint16) {
		if len(token)+len(pw) > 24 || len(body) > 200 {
			t.Skip() // the naive reading tries everything
		}
		recalling := func(k Key) *Scrub {
			var s Scrub
			s.Add(pw)
			s.Recall(k, []Digest{key.Digest(token)})
			return &s
		}
		want := recalling(key).String(string(body))
		s := recalling(key)
		r := s.Reader(&chunked{b: body, step: int(step) + 1})
		once, needed, err := firstPass(r)
		got, aerr := io.ReadAll(s.again(&chunked{b: once, step: int(step)/2 + 1}, Whole))
		if !needed && string(got) != string(once) {
			t.Fatalf("nothing recalled, %q read again became %q", once, got)
		}
		if err != nil || aerr != nil || string(got) != want {
			t.Fatalf("read %q (%v, %v), want %q", got, err, aerr, want)
		}
		cut := once[:int(at)%(len(once)+1)]
		if kept, err := io.ReadAll(s.again(&chunked{b: cut, step: int(step)/3 + 1}, Cut)); err != nil ||
			!strings.HasPrefix(want, string(kept)) {
			t.Fatalf("%q cut to %d bytes, read again as cut: %q (%v), want a start of %q", once, len(cut), kept, err, want)
		}
		if a, b, ok := stands(once), stands(got), !bytes.Contains(body, []byte(markerPrefix)); ok && a != b {
			t.Fatalf("%q, standing for %d bytes, read again became %q, for %d", once, a, got, b)
		}
		if naive := naiveRecall(token, pw, string(body)); want != naive {
			t.Fatalf("%q became %q, naively %q", body, want, naive)
		}
		if got := recalling(other).String(string(body)); pw == "" && got != string(body) {
			t.Fatalf("digests under another key made %q of %q", got, body)
		}
	})
}

// naiveRecall is body scrubbed of pw's forms, and of token's from where a string between two quotes no backslash escapes
// first held it whole, in a form that readings knows; then, when one did, again from the start, each redaction standing for its
// count of any bytes, at least one, so a recalled form is met through it and joined to it.
func naiveRecall(token, pw, body string) string {
	var quotes []int
	for i := range len(body) {
		if body[i] == '"' && (i-len(strings.TrimRight(body[:i], `\`)))%2 == 0 {
			quotes = append(quotes, i)
		}
	}
	var s Scrub
	s.Add(pw)
	needles := naives(&s.forms)
	had := len(needles)
	for i := 1; i < len(quotes) && token != "" && len(needles) == had; i++ {
		raw, v := body[quotes[i-1]+1:quotes[i]], ""
		if !strings.Contains(raw, `\`) {
			v = raw
		} else if json.Unmarshal([]byte(`"`+raw+`"`), &v) != nil {
			continue
		}
		if len(raw) > maxWritten*len(token) || !slices.Contains(readings(v), token) {
			continue
		}
		s.Add(token)
		found := func(n naive) bool { return slices.Contains(n.ends(cells(raw, 0)), len(raw)) }
		if !slices.ContainsFunc(naives(&s.forms), found) {
			s.forms.add(raw, exact)
		}
		needles = naives(&s.forms)
		for k := had; k < len(needles); k++ {
			needles[k].from = quotes[i-1] + 1
		}
		break
	}
	once := naiveScrub(needles, body)
	if len(needles) == had {
		return once
	}
	return naiveAgain(needles, had, once)
}

// naiveAgain is v read again for needles: each from had on met through redactions too, by trying it at every
// place, and the bytes of it beside a redaction joined to that redaction.
func naiveAgain(needles []naive, had int, v string) string {
	type item struct {
		text string
		n    int64 // a redaction's count, at least one, or -1 for text
		as   string
	}
	var items []item
	for i, from := 0, 0; i <= len(v); i++ {
		m := 0
		if i < len(v) {
			m = MarkedAt(v[i:min(len(v), i+maxMarker)])
		}
		if m == 0 && i < len(v) {
			continue
		}
		if i > from {
			items = append(items, item{text: v[from:i], n: -1})
		}
		if m > 0 {
			c, _ := strconv.ParseInt(v[i+len(markerPrefix):i+m-1], 10, 64)
			items = append(items, item{n: max(c, 1), as: v[i : i+m]})
		}
		from, i = i+m, i+m-1
		if m == 0 {
			break
		}
	}
	lefts, rights := map[int]int{}, map[int]int{}
	for _, f := range needles[had:] {
		var all []cell
		for k, it := range items {
			if it.n < 0 {
				all = append(all, cells(it.text, k)...)
				continue
			}
			for range min(it.n, int64(f.longest())) {
				all = append(all, cell{item: k, any: true})
			}
		}
		for p := range all {
			for _, end := range f.ends(all[p:]) {
				met := all[p : p+end]
				for j := 0; j < len(met); {
					c, e := met[j], j
					for e+1 < len(met) && met[e+1].item == c.item {
						e++
					}
					if !c.any {
						if j > 0 { // from the start of its item, as another comes before it
							lefts[c.item] = max(lefts[c.item], met[e].off+1)
						}
						if old, ok := rights[c.item]; e+1 < len(met) && (!ok || c.off < old) {
							rights[c.item] = c.off
						}
					}
					j = e + 1
				}
			}
		}
	}
	type union struct {
		start, end  int
		left, right bool
	}
	var out strings.Builder
	pending, count, joined, as, reaches := false, int64(0), false, "", false // reaches: a union runs up to the next
	flush := func() {
		if pending {
			if joined {
				out.WriteString(Redaction(int(count)))
			} else {
				out.WriteString(as)
			}
		}
		pending, joined = false, false
	}
	for k, it := range items {
		if it.n >= 0 {
			if reaches {
				count, joined, reaches = sat(count, it.n), true, false
			} else {
				flush()
				pending, count, as = true, it.n, it.as
			}
			continue
		}
		var us []union
		for _, n := range needles {
			for i := range len(it.text) {
				if ends := n.ends(cells(it.text[i:], 0)); len(ends) > 0 {
					us = append(us, union{start: i, end: i + slices.Max(ends)})
				}
			}
		}
		if l, ok := lefts[k]; ok {
			us = append(us, union{start: 0, end: l, left: true})
		}
		if r, ok := rights[k]; ok {
			us = append(us, union{start: r, end: len(it.text), right: true})
		}
		slices.SortFunc(us, func(a, b union) int { return a.start - b.start })
		var merged []union
		for _, u := range us {
			if n := len(merged); n > 0 && u.start < merged[n-1].end {
				last := &merged[n-1]
				last.end, last.left, last.right = max(last.end, u.end), last.left || u.left, last.right || u.right
				continue
			}
			merged = append(merged, u)
		}
		at := 0
		for i, u := range merged {
			if i != 0 || !u.left {
				flush()
			}
			out.WriteString(it.text[at:u.start])
			switch {
			case u.left:
				count, joined = sat(count, int64(u.end-u.start)), true
			case u.right:
				pending, count, joined = true, int64(u.end-u.start), true
			default:
				out.WriteString(Redaction(u.end - u.start))
			}
			if u.right {
				reaches = true
			} else {
				flush()
			}
			at = u.end
		}
		if len(merged) == 0 {
			flush()
		}
		out.WriteString(it.text[at:])
	}
	flush()
	return out.String()
}
