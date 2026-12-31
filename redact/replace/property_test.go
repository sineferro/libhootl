// SPDX-License-Identifier: BSD-3-Clause

package replace_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"math/rand/v2"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/sineferro/libhootl/hwid"
	"github.com/sineferro/libhootl/redact/replace"
)

var base64Run = regexp.MustCompile(`[A-Za-z0-9+/_-]{8,}={0,2}`)

// everything is text and all that it says once it is decoded, some layers deep, without the package that is tested.
func everything(text string, depth int) string {
	out := strings.ToLower(text) + "\n"
	if depth == 0 {
		return out
	}
	seen := map[string]bool{text: true}
	read := func(t string) {
		if !seen[t] {
			seen[t] = true
			out += everything(t, depth-1)
		}
	}
	read(html.UnescapeString(text))
	if t, err := url.PathUnescape(text); err == nil {
		read(t)
	}
	var s string
	if json.Unmarshal([]byte(`"`+text+`"`), &s) == nil {
		read(s)
	}
	for _, run := range base64Run.FindAllString(text, -1) {
		for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			if b, err := enc.DecodeString(strings.TrimRight(run, "=")); err == nil {
				read(string(b))
			}
		}
	}
	return out
}

var separators = strings.NewReplacer(":", "", "-", "", ".", "", "_", "")

// numbers are the values of the generator, each with the ways to write it.
type planted struct {
	was, now string
	ways     []func(string) string
}

func plantedValues() []planted {
	same := func(v string) string { return v }
	number := []func(string) string{same, strings.ToUpper}
	for _, like := range []string{"00:00:00:00:00:00", "00-00-00-00-00-00", "0000.0000.0000"} {
		number = append(number, func(v string) string { return hwid.Digits(v).WriteAs(like) })
	}
	guid := []func(string) string{same}
	for _, like := range []string{"0x0000000000000000", "0000:0000:0000:0000", "00:00:00:00:00:00:00:00", "0000-0000-0000-0000"} {
		guid = append(guid, func(v string) string { return hwid.Digits(v).WriteAs(like) })
	}
	return []planted{
		{"rvb2k9q7741", "xkd4m1t0093", []func(string) string{same, strings.ToUpper}},
		{"rvhost07", "alpha", []func(string) string{same, strings.ToUpper}},
		{"jplanted", "someone", []func(string) string{same}},
		{"02005ea1b2c3", "0a11225a3344", number},
		{"02005efffea1b2c3", "0a1122fffe5a3344", guid},
		{"5f1a6c3e9b2d4e7f8a01c2d3e4f5a6b7", "00112233445546778899aabbccddeeff", []func(string) string{same,
			func(v string) string {
				return hwid.Digits(v).WriteAs("00000000-0000-0000-0000-000000000000")
			}}},
		{"rv-Late.Pass8", "<redacted:13>", []func(string) string{same}},
	}
}

// wraps are texts that hold a value, some of them in a coding.
func wraps() []func(string) string {
	escape := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	return []func(string) string{
		func(s string) string { return "2031-04-05 daemon[7]: " + s + " (ok)" },
		func(s string) string { return "open /home/" + s + "/.cache" },
		func(s string) string { return "GET /redfish/v1/Chassis/" + s + "/Power 200" },
		func(s string) string { return "/x/" + escape(s) + "/y" },
		func(s string) string { return "/x/" + escape(escape(s)) },
		func(s string) string { b, _ := json.Marshal(map[string]string{"Id": "\t" + s}); return string(b) },
		func(s string) string { return "<td>" + html.EscapeString("<"+s+">") + "</td>" },
		func(s string) string { return "data " + in64("unit "+s+", as told") },
		func(s string) string { return "tok=" + base64.RawURLEncoding.EncodeToString([]byte(s+" ??>")) },
		func(s string) string { return in64("in " + in64("[ "+s+" ]")) },
	}
}

func TestNothingIsLeft(t *testing.T) {
	values := plantedValues()
	r, err := replacer(t, replace.Options{}).With(replace.Secret("password", "rv-Late.Pass8"))
	if err != nil {
		t.Fatal(err)
	}
	around, rng := wraps(), rand.New(rand.NewPCG(7, 41))
	for range 4000 {
		counts := make([]int, len(values))
		var text strings.Builder
		for range 1 + rng.IntN(5) {
			k := rng.IntN(len(values))
			v := values[k]
			counts[k]++
			way := v.ways[rng.IntN(len(v.ways))](v.was)
			text.WriteString(around[rng.IntN(len(around))](way) + []string{" ", "\n", ", ", " | "}[rng.IntN(4)])
		}
		got := r.Text(text.String())
		all := everything(got.Text, 4)
		bare := separators.Replace(all)
		for k, v := range values {
			was := strings.ToLower(v.was)
			if strings.Contains(all, was) || strings.Contains(bare, separators.Replace(was)) {
				t.Fatalf("%q became %q, which holds %q", text.String(), got.Text, was)
			}
			replaced := 0
			for _, f := range got.Replaced {
				if strings.EqualFold(separators.Replace(standing(t, got.Text, f)), separators.Replace(v.now)) {
					replaced++
				}
			}
			if replaced != counts[k] {
				t.Fatalf("%q became %q: %q stands there %d times, and stood %d times", text.String(), got.Text, v.now, replaced,
					counts[k])
			}
		}
		if again := r.Text(got.Text); again.Text != got.Text || len(again.Replaced)+len(again.Left) != 0 {
			t.Fatalf("%q became %q when read again, with %+v", got.Text, again.Text, again.Replaced)
		}
	}
}

// standing is what stands at f, with its escapes undone.
func standing(t *testing.T, text string, f replace.Found) string {
	t.Helper()
	s := inner(t, text, f.In)[f.Start:f.End]
	for range f.Form.Escapes {
		if u, err := url.PathUnescape(s); err == nil {
			s = u
		}
		s = html.UnescapeString(s)
	}
	return strings.TrimPrefix(s, "0x")
}

func checkFound(t *testing.T, text string, found []replace.Found) {
	t.Helper()
	last := 0
	for _, f := range found {
		if f.In != nil {
			continue
		}
		if f.Start < 0 || f.End < f.Start || f.End > len(text) || f.Start < last {
			t.Fatalf("%q has nothing at %+v", text, f)
		}
		last = f.Start
	}
}

func FuzzText(f *testing.F) {
	for _, s := range []string{"", "unit RVB2K9Q7741 on rvhost07.lab.example at 198.51.100.17",
		"/x/RVB2K9Q7741%2F02%3A00%3A5e%3Aa1%3Ab2%3Ac3?q=rvhost07+a",
		"0200.5ea1.b2c3 02005EA1B2C3 0x02005efffea1b2c3 ::ffff:198.51.100.17 2001:db8::a1:7",
		`\u0052VB2K9Q7741\\n\"`, "%%%2 &#82; &;",
		in64("root:admin"), in64("a " + in64("b rvhost07")), "52 56 42 32 4b 39 51 37 37 34 31",
		"http://a:b@h/?x=y -P admin password=admin",
		"-----BEGIN PRIVATE KEY-----", "<redacted:5>RVB2K9Q7741", in64("x swordfish") + "\n" + in64("rvhost07 and more"),
		`\ud83d\ude00 \x41 \`,
		"\x93\x93\x93\x93\x93\x93Q7741K!XXXX0dRVB2K9Q7741"} {
		f.Add(s)
	}
	r := replacer(f, replace.Options{})
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 4096 {
			return
		}
		got := r.Text(text)
		checkFound(t, got.Text, got.Replaced)
		checkFound(t, got.Text, got.Left)
		if len(got.Replaced) == 0 && got.Text != text {
			t.Fatalf("%q became %q and nothing is told", text, got.Text)
		}
		for _, f := range r.Find(text) {
			if f.Start < 0 || f.End > len(text) || f.End <= f.Start {
				t.Fatalf("%q has nothing at %+v", text, f)
			}
		}
		low := bytes.ToLower([]byte(strings.ToValidUTF8(got.Text, "?")))
		if len(low) != len(got.Text) {
			return // the places would not be those of the text
		}
		for _, was := range []string{"rvb2k9q7741", strings.ToLower(password)} {
			if i := bytes.Index(low, []byte(was)); i >= 0 && !told(got, i, i+len(was)) {
				t.Fatalf("%q became %q, which holds %q untold", text, got.Text, was)
			}
		}
	})
}

// told says whether the text at [i, j) is told of as left, or as part of something that was written.
func told(r replace.Result, i, j int) bool {
	for _, f := range append(r.Left[:len(r.Left):len(r.Left)], r.Replaced...) {
		start, end := f.Start, f.End
		if f.In != nil {
			run := f.In
			for run.In != nil {
				run = run.In
			}
			start, end = run.Start, run.End
		}
		if start < j && i < end {
			return true
		}
	}
	return false
}

// One Replacer serves many goroutines while others make new ones of it.
func TestConcurrent(t *testing.T) {
	r := replacer(t, replace.Options{})
	const in = "RVB2K9Q7741 02:00:5e:a1:b2:c3 swordfish " + password
	want := r.Text(in).Text
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			mine := r
			for i := range 50 {
				if got := mine.Text(in).Text; got != want {
					t.Errorf("became %q", got)
				}
				next, err := mine.With(replace.Text("serial", fmt.Sprintf("RVG%dN%d", g, i), fmt.Sprintf("QQG%dN%d", g, i)))
				if err != nil {
					t.Error(err)
					return
				}
				mine = next
			}
		})
	}
	wg.Wait()
}

// A hundred thousand numbers take the memory of one spelling of each.
func TestManyNumbers(t *testing.T) {
	const n = 100_000
	values := make([]replace.Value, n)
	for i := range values {
		values[i] = replace.Number("mac", hwid.Digits(fmt.Sprintf("02005e%06x", 7*i+1)),
			hwid.Digits(fmt.Sprintf("0a1122%06x", 7*i+3)))
	}
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := heap()
	r, err := replace.New(values, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// All spellings of a MAC address and of its GUIDs, in a set of texts, take over 8000.
	const most = 400
	if each := (heap() - before) / n; each > most {
		t.Errorf("a number takes %d bytes, want %d at most", each, most)
	}
	if got := r.Text("at 0200.5e00.0001, 02-00-5E-0A-AE-5A and 0x02005efffe000001").Text; got !=
		"at 0a11.2200.0003, 0A-11-22-0A-AE-5C and 0x0a1122fffe000003" {
		t.Errorf("became %q", got)
	}
	runtime.KeepAlive(values)
}

func BenchmarkText(b *testing.B) {
	lines := map[string]string{
		"message": "Fan 7 of the tray went from 4100 to 4107 RPM, key: value",
		"values":  "unit RVB2K9Q7741 at 02:00:5e:a1:b2:c3 on rvhost07",
		"dump":    strings.TrimSpace(strings.Repeat("5a a7 3f 00 ", 16)),
		"url":     "GET /redfish/v1/Chassis/RVB2K9Q7741/Power%2FA?x=1 200",
	}
	r := replacer(b, replace.Options{})
	for name, line := range lines {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(line)))
			for b.Loop() {
				r.Text(line)
			}
		})
	}
}
