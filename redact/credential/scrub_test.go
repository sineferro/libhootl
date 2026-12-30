// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf8"
)

func TestScrub(t *testing.T) {
	const secret = `p@ss/w"rd<&` + "\u00e9"
	t.Run("every form of a secret", func(t *testing.T) {
		var s Scrub
		s.Add(secret)
		for _, f := range []string{secret, `p@ss/w\"rd<&` + "\u00e9", `p@ss/w\"rd<&` + "\u00e9",
			`p@ss\/w\"rd<&` + "\u00e9", "p%40ss%2Fw%22rd%3C%26%C3%A9", "p@ss%2Fw%22rd%3C&%C3%A9", "p%40ss%2fw%22rd%3c%26%c3%a9",
			"p@ss%2fw%22rd%3c&%c3%a9", base64.StdEncoding.EncodeToString([]byte(secret)),
			base64.URLEncoding.EncodeToString([]byte(secret)), base64.RawStdEncoding.EncodeToString([]byte(secret)),
			base64.RawURLEncoding.EncodeToString([]byte(secret)),
			// \u escapes of HTML's characters, of those past ASCII, or of all, in either case of hex
			`p@ss/w\"rd\u003c\u0026` + "\u00e9", `p@ss/w\"rd\u003C\u0026` + "\u00e9", `p@ss/w\"rd<&\u00e9`, `p@ss/w\"rd<&\u00E9`,
			`p@ss/w\"rd\u003c\u0026\u00e9`, `p@ss/w\"rd\u003C\u0026\u00E9`,
			`\u0070\u0040\u0073\u0073\u002f\u0077\u0022\u0072\u0064\u003c\u0026\u00e9`,
			`\u0070\u0040\u0073\u0073\u002F\u0077\u0022\u0072\u0064\u003C\u0026\u00E9`,
			// HTML entities, named, decimal and hex
			"p@ss/w&quot;rd&lt;&amp;\u00e9", "p@ss/w&#34;rd&#60;&#38;\u00e9", "p@ss/w&#x22;rd&#x3c;&#x26;\u00e9",
			// encodeURIComponent, then hex in either case
			"p%40ss%2Fw%22rd%3C%26%C3%A9", hex.EncodeToString([]byte(secret)),
			strings.ToUpper(hex.EncodeToString([]byte(secret))),
		} {
			if got, want := s.String("<"+f+">"), "<"+Redaction(len(f))+">"; got != want {
				t.Errorf("String(%q) = %q, want %q", "<"+f+">", got, want)
			}
		}
	})
	t.Run("a byte that is not UTF-8, as a JSON writer replaces it", func(t *testing.T) {
		var s Scrub
		s.Add("fake\xffpass")
		for _, f := range []string{`fake\ufffdpass`, "fake\ufffdpass", "fake%FFpass"} {
			if s.String(f) != Redaction(len(f)) {
				t.Errorf("String(%q) = %q", f, s.String(f))
			}
		}
	})
	t.Run("as encodeURIComponent writes it, unlike a query or a path", func(t *testing.T) {
		var s Scrub
		s.Add("fa&ke p*ss<\u00e9")
		if f := "fa%26ke%20p*ss%3C%C3%A9"; s.String(f) != Redaction(len(f)) {
			t.Errorf("String(%q) = %q", f, s.String(f))
		}
	})
	t.Run("base64 from any offset, where the stable part is long enough", func(t *testing.T) {
		var s Scrub
		s.Add(secret)
		s.Add("admin")
		for _, e := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
			for _, pad := range []string{"", "x", "xy"} {
				enc := e.EncodeToString([]byte(pad + secret + "tail"))
				if got := s.String(enc); strings.Contains(got, enc[len(enc)/2-2:len(enc)/2+2]) {
					t.Errorf("%q, the secret after %d bytes, kept its middle: %q", enc, len(pad), got)
				}
			}
		}
		// The stable part of a five-byte secret at an offset is six characters: too short to match on.
		if enc := base64.StdEncoding.EncodeToString([]byte("xadmin")); s.String(enc) != enc {
			t.Errorf("%q, a short secret at an offset, became %q", enc, s.String(enc))
		}
	})
	t.Run("nothing else", func(t *testing.T) {
		var none, s Scrub
		s.Add(secret)
		held := len(s.forms.texts)
		s.Add("")
		s.Add(secret)
		for _, v := range []string{"", "p@ss/w", `p@ss/w"rd<`, "plain text"} {
			if got := s.String(v); got != v {
				t.Errorf("String(%q) = %q, want it kept", v, got)
			}
		}
		if got := none.String(secret); got != secret {
			t.Errorf("a scrub holding none gave %q", got)
		}
		if len(s.forms.texts) != held {
			t.Errorf("%d texts after the empty secret and the same one again, want %d", len(s.forms.texts), held)
		}
	})
	t.Run("overlapping occurrences as one redaction of their union", func(t *testing.T) {
		var s Scrub
		for _, v := range []string{"fake-pass", "ssTAIL99", "L99x"} {
			s.Add(v)
		}
		for in, want := range map[string]string{"fake-passTAIL99": "<redacted:15>", "fake-passTAIL99x!": "<redacted:16>!",
			"fake-pass ssTAIL99": "<redacted:9> <redacted:8>"} {
			if got := s.String(in); got != want {
				t.Errorf("String(%q) = %q, want %q", in, got, want)
			}
		}
	})
	t.Run("the leftmost, then the longest", func(t *testing.T) {
		var s Scrub
		for _, v := range []string{"bcd", "abc", "abcdef"} {
			s.Add(v)
		}
		for in, want := range map[string]string{"xabcdx": "x<redacted:4>x", "xabcdefx": "x<redacted:6>x",
			"bcdabc": "<redacted:3><redacted:3>", "xbcdx": "x<redacted:3>x"} {
			if got := s.String(in); got != want {
				t.Errorf("String(%q) = %q, want %q", in, got, want)
			}
		}
	})
}

func TestScrubReader(t *testing.T) {
	var s Scrub
	s.Add("tok-0123456789")
	s.Add("pw")
	body := strings.Repeat("a tok-0123456789 and pw, ", 5000)
	want := s.String(body)
	if want == body {
		t.Fatal("the body holds no secret")
	}
	for name, r := range map[string]io.Reader{"whole": strings.NewReader(body),
		"a byte at a time": iotest.OneByteReader(strings.NewReader(body)),
		"in halves":        iotest.HalfReader(strings.NewReader(body)),
		"an error at the end": io.MultiReader(strings.NewReader(body),
			iotest.ErrReader(io.ErrUnexpectedEOF))} {
		x := s.Reader(r)
		var got bytes.Buffer
		buf := make([]byte, 7)
		var err error
		for err == nil {
			var n int
			n, err = x.Read(buf)
			got.Write(buf[:n])
			if len(x.in) >= 2*s.longest {
				t.Fatalf("%s: it held %d bytes back, past twice the longest form's %d", name, len(x.in), s.longest)
			}
		}
		if got.String() != want {
			t.Errorf("%s: read %d bytes unlike String's %d", name, got.Len(), len(want))
		}
		if wantErr := io.EOF; name == "an error at the end" && err != io.ErrUnexpectedEOF || name != "an error at the end" &&
			err != wantErr {
			t.Errorf("%s: ended with %v", name, err)
		}
	}
}

// TestScrubReadsAhead pins that the Reader matches only once it holds twice the longest form, or the input has ended:
// matching on less would match its held-back bytes again on every read, as many times as reads are small.
func TestScrubReadsAhead(t *testing.T) {
	var s Scrub
	s.Add(strings.Repeat("<", 1<<10))
	src := &counting{r: iotest.OneByteReader(strings.NewReader(strings.Repeat("a", 64<<10)))}
	x := s.Reader(src)
	if n, err := x.Read(make([]byte, 1)); n != 1 || err != nil || src.n < 2*s.longest {
		t.Errorf("the first byte came after %d read (%d, %v), want at least %d", src.n, n, err, 2*s.longest)
	}
	short := s.Reader(strings.NewReader("ab"))
	if got, err := io.ReadAll(short); string(got) != "ab" || err != nil {
		t.Errorf("an input shorter than the longest form read %q, %v", got, err)
	}
}

// spelledLong is s with each character written as long as may be.
func spelledLong(s string) string {
	return each(s, func(r rune) string {
		return slices.MaxFunc(escapes(r, string(r), plain(r)), func(a, b string) int { return len(a) - len(b) })
	})
}

// TestScrubLongestSpelling pins that a secret written as long as may be is found wherever a read ends.
func TestScrubLongestSpelling(t *testing.T) {
	const secret = `p"&-+x`
	written := spelledLong(secret)
	var s Scrub
	s.Add(secret)
	if len(written) != s.longest {
		t.Fatalf("%q has %d bytes, and the longest form %d", written, len(written), s.longest)
	}
	for pad := range 3 * s.longest {
		body := strings.Repeat(".", pad)
		got, err := io.ReadAll(s.Reader(&chunked{b: []byte(body + written + body), step: 1}))
		if want := body + Redaction(len(written)) + body; err != nil || string(got) != want {
			t.Fatalf("after %d bytes: %q (%v), want %q", pad, got, err, want)
		}
	}
}

// TestScrubWithin pins that a secret within a longer one does not hide that one where a read ends between their ends.
// Before them stands the longer one without its last byte, as what may be a secret is followed past where others may start.
func TestScrubWithin(t *testing.T) {
	const first, short, rest = "tok", "SHORTpw12", `"&+"&+`
	written := first + short + spelledLong(rest)
	var s Scrub
	s.Add(first + short + rest)
	s.Add(short)
	for pad := range 3 * s.longest {
		body := strings.Repeat(".", pad)
		got, err := io.ReadAll(s.Reader(&chunked{b: []byte(body + written[:len(written)-1] + written + body), step: 1}))
		want := body + strings.Replace(written[:len(written)-1], short, Redaction(len(short)), 1) + Redaction(len(written)) + body
		if err != nil || string(got) != want {
			t.Fatalf("after %d bytes: %q (%v), want %q", pad, got, err, want)
		}
	}
}

type counting struct {
	r io.Reader
	n int
}

func (c *counting) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// TestScrubLongUnion pins that a union longer than the Reader holds is written as adjacent redactions, every byte of
// it redacted, and that the Reader holds no more than the bound while it reads one.
func TestScrubLongUnion(t *testing.T) {
	var s Scrub
	s.Add("aa")
	run := strings.Repeat("a", 4*maxSpan+1)
	x := s.Reader(strings.NewReader("<" + run + ">"))
	var got bytes.Buffer
	buf := make([]byte, 512)
	for {
		n, err := x.Read(buf)
		got.Write(buf[:n])
		if len(x.in) > maxSpan+2*scrubChunk {
			t.Fatalf("it held %d bytes back, past the bound", len(x.in))
		}
		if err != nil {
			break
		}
	}
	out := strings.TrimSuffix(strings.TrimPrefix(got.String(), "<"), ">")
	total := 0
	for out != "" {
		m := MarkedAt(out)
		if m == 0 {
			t.Fatalf("%.40q is no redaction", out)
		}
		n, _ := strconv.Atoi(out[len(markerPrefix) : m-1])
		total, out = total+n, out[m:]
	}
	if total != len(run) {
		t.Errorf("the redactions cover %d bytes, want the run's %d", total, len(run))
	}
}

// TestScrubUncleanEnd pins that a Reader whose source fails redacts a last few bytes that begin a form, then
// returns the failure; a clean end keeps them.
func TestScrubUncleanEnd(t *testing.T) {
	var s Scrub
	s.Add("fake-pass")
	fault := errors.New("cut")
	got, err := io.ReadAll(s.Reader(io.MultiReader(strings.NewReader("a fake-pa"), iotest.ErrReader(fault))))
	if string(got) != "a "+Redaction(7) || err != fault {
		t.Errorf("read %q (%v), want the tail redacted and the fault", got, err)
	}
	s.Add("abab-9xx")
	if got, _ := io.ReadAll(s.Reader(io.MultiReader(strings.NewReader("in aba"), iotest.ErrReader(fault)))); string(got) !=
		"in "+Redaction(3) {
		t.Errorf("read %q, want all that a secret may start with redacted, and not only its last byte", got)
	}
	if got, err := io.ReadAll(s.Reader(strings.NewReader("a fake-pa"))); string(got) != "a fake-pa" || err != nil {
		t.Errorf("read %q (%v), want it kept", got, err)
	}
}

// FuzzScrub holds the streaming scrub to the whole-value one however its input is split, and the whole-value one to
// a naive reading of what it replaces.
func FuzzScrub(f *testing.F) {
	f.Add("fake-pass", "stub-session-token-1", []byte(`{"D":"fake-pass","T":"stub-session-token-1","B":"ZmFrZS1wYXNz"}`),
		uint8(3))
	f.Add("ab", "abab", []byte("abababab"), uint8(1))
	f.Add(`p"/<`, "", []byte(`p\"\/< p%22%2F%3C`), uint8(0))
	f.Add("\x8f", "", []byte("\xcb\x8f"), uint8(0))
	f.Add("ab", "", []byte("abab"), uint8(2))
	f.Fuzz(func(t *testing.T, one, two string, body []byte, step uint8) {
		if len(one)+len(two) > 40 || len(body) > 200 {
			t.Skip() // the naive reading tries everything
		}
		var s Scrub
		s.Add(one)
		s.Add(two)
		want := s.String(string(body))
		got, err := io.ReadAll(s.Reader(&chunked{b: body, step: int(step) + 1}))
		if err != nil || string(got) != want {
			t.Fatalf("read %q (%v), want %q", got, err, want)
		}
		if naive := naiveScrub(naives(&s.forms), string(body)); want != naive {
			t.Fatalf("%q became %q, naively %q", body, want, naive)
		}
	})
}

// stands is how many bytes v stands for: its text, and each redaction's count.
func stands(v []byte) int {
	n := 0
	for i := 0; i < len(v); i++ {
		if m := MarkedAt(string(v[i:min(len(v), i+maxMarker)])); m > 0 {
			c, _ := strconv.Atoi(string(v[i+len(markerPrefix) : i+m-1]))
			n, i = n+max(c, 1), i+m-1
			continue
		}
		n++
	}
	return n
}

// naive is a text of a forms, as the ways to write each of its characters.
type naive struct {
	raw  []string
	more [][]string // of which a letter may have either case
	from int        // where in a body it may start first
}

func naives(f *forms) []naive {
	var out []naive
	for _, t := range f.texts {
		var n naive
		for rest := t.text; rest != ""; {
			r, size := utf8.DecodeRuneInString(rest)
			plain := isLetter(r) || r >= '0' && r <= '9'
			var more []string
			switch {
			case t.how == full, t.how == symbols && !plain:
				more = escapes(r, rest[:size], plain)
			case t.how == hexed:
				more = []string{rest[:size]}
			}
			n.raw, n.more, rest = append(n.raw, rest[:size]), append(n.more, more), rest[size:]
		}
		out = append(out, n)
	}
	return out
}

// cell is a byte of a body, or one of any value.
type cell struct {
	b         byte
	any       bool
	item, off int
}

func cells(v string, item int) []cell {
	out := make([]cell, len(v))
	for i := range len(v) {
		out[i] = cell{b: v[i], item: item, off: i}
	}
	return out
}

// ends are the lengths in which body starts with n, by trying each way to write each character at each place that the
// characters before it lead to.
func (n naive) ends(body []cell) []int {
	is := func(c cell, b byte, fold bool) bool {
		return c.any || c.b == b || fold && c.b < 0x80 && strings.EqualFold(string(rune(c.b)), string(rune(b)))
	}
	starts := func(at int, w string, fold bool) bool {
		for i := range len(w) {
			if at+i >= len(body) || !is(body[at+i], w[i], fold) {
				return false
			}
		}
		return true
	}
	at := map[int]bool{0: true}
	for k, raw := range n.raw {
		next := map[int]bool{}
		for a := range at {
			if starts(a, raw, false) {
				next[a+len(raw)] = true
			}
			for _, w := range n.more[k] {
				if starts(a, w, true) {
					next[a+len(w)] = true
				}
			}
		}
		if at = next; len(at) == 0 {
			break
		}
	}
	return slices.Collect(maps.Keys(at))
}

func (n naive) longest() int {
	sum := 0
	for k, raw := range n.raw {
		most := len(raw)
		for _, w := range n.more[k] {
			most = max(most, len(w))
		}
		sum += most
	}
	return sum
}

// naiveScrub is body with each run of overlapping occurrences of needles replaced by one redaction.
func naiveScrub(needles []naive, body string) string {
	var spans []span
	all := cells(body, 0)
	for i := range len(body) {
		for _, n := range needles {
			if i < n.from {
				continue
			}
			if ends := n.ends(all[i:]); len(ends) > 0 {
				spans = append(spans, span{i, i + slices.Max(ends)})
			}
		}
	}
	slices.SortFunc(spans, func(a, b span) int { return a.start - b.start })
	var out strings.Builder
	at := 0
	for i := 0; i < len(spans); {
		u := spans[i]
		for i++; i < len(spans) && spans[i].start < u.end; i++ {
			u.end = max(u.end, spans[i].end)
		}
		out.WriteString(body[at:u.start] + Redaction(u.end-u.start))
		at = u.end
	}
	return out.String() + body[at:]
}

// chunked reads b out step bytes at a time.
type chunked struct {
	b    []byte
	step int
}

func (c *chunked) Read(p []byte) (int, error) {
	if len(c.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p[:min(len(p), c.step)], c.b)
	c.b = c.b[n:]
	return n, nil
}

// TestScrubStartOnly pins that a body which breaks off within a secret keeps none of it, not even its first byte, however it is
// written.
func TestScrubStartOnly(t *testing.T) {
	var s Scrub
	for i := range 100 {
		s.Add(fmt.Sprintf("&pW%02d<x/Q", i))
	}
	for _, spelled := range []string{"&pW07<x/Q", "&amp;pW07&lt;x/Q", "%26pW07%3Cx%2FQ", `\u0026pW07\u003cx/Q`} {
		for n := 1; n <= len(spelled); n++ {
			broken := io.MultiReader(strings.NewReader("so "+spelled[:n]), iotest.ErrReader(io.ErrUnexpectedEOF))
			got, err := io.ReadAll(s.Reader(broken))
			if want := "so " + Redaction(n); string(got) != want || !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("%q broken off gave %q, %v; want %q", spelled[:n], got, err, want)
			}
		}
	}
}

// TestScrubSecretInHexOfAnother pins that a secret which is another's hex is still found as a secret itself is.
func TestScrubSecretInHexOfAnother(t *testing.T) {
	var s Scrub
	s.Add("abcdefgh")
	s.Add("6162636465666768")
	if got := s.String(`\u0036162636465666768`); got != Redaction(21) {
		t.Errorf("it became %q", got)
	}
}

// TestScrubLineEnds pins that a secret of several lines is found whatever ends them, also where the last one lacks its end.
func TestScrubLineEnds(t *testing.T) {
	const unix = "-----BEGIN FAKE KEY-----\nTm90IGEga2V5IGF0\nIGFsbCwgcmVhbGx5\n-----END FAKE KEY-----"
	dos := strings.ReplaceAll(unix, "\n", "\r\n")
	for _, secret := range []string{unix, unix + "\n", dos, dos + "\r\n"} {
		var s Scrub
		s.Add(secret)
		for _, body := range []string{unix, dos} {
			for name, write := range map[string]func(string) string{"as it is": func(s string) string { return s },
				"in JSON": goJSON, "in base64": base64Of,
				"in hex": func(s string) string { return hex.EncodeToString([]byte(s)) }} {
				if got := s.String("<" + write(body) + ">"); got != "<"+Redaction(len(write(body)))+">" {
					t.Errorf("%.30q..., %s, became %q", body, name, got)
				}
			}
			if got := s.String(base64Of("x:" + body + "\n")); strings.Contains(got, "Tm90") || !Holds(got) || len(got) > 25 {
				t.Errorf("%.30q... within base64 became %q", body, got)
			}
		}
		if got := s.String(secret); got != Redaction(len(secret)) {
			t.Errorf("%q itself became %q", secret, got)
		}
	}
	// One line is found only as it is: without its end it may be a common word.
	var s Scrub
	s.Add("on\n")
	if got := s.String("on and on\n"); got != "on and "+Redaction(3) {
		t.Errorf("one line became %q", got)
	}
}

// TestScrubCore pins the least of a secret's base64 that is found inside the base64 of a longer text: eight characters.
func TestScrubCore(t *testing.T) {
	for _, c := range []struct {
		secret string
		found  bool
	}{{"kW3?z9", false}, {"kW3?z9q", true}} { // after one byte they have 7 characters and 8 that depend on them alone
		var s Scrub
		s.Add(c.secret)
		in := base64Of("x" + c.secret + "yz")
		if got := s.String(in); Holds(got) != c.found {
			t.Errorf("a secret of %d bytes: %q became %q", len(c.secret), in, got)
		}
	}
}
