// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"html/template"
	"io"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

// encoder writes a text as some program would, without the quotes that it puts around it.
type encoder struct {
	name string
	of   func(string) string
}

// encoders are those of Go itself, and the rules of those of other languages.
var encoders = []encoder{
	{"nothing", func(s string) string { return s }},

	{"Go html.EscapeString", html.EscapeString},
	{"Go template.JSEscapeString", template.JSEscapeString},
	{"Go xml.EscapeText", func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}},
	{"Go json.Marshal", goJSON},
	{"Go json.Encoder without HTML", func(s string) string {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		_ = e.Encode(s)
		return unquote(strings.TrimSuffix(b.String(), "\n"))
	}},
	{"Go url.QueryEscape", url.QueryEscape},
	{"Go url.PathEscape", url.PathEscape},
	{"Go url.UserPassword", func(s string) string { return strings.TrimPrefix(url.UserPassword("u", s).String(), "u:") }},
	{"Go url.URL path", func(s string) string { return strings.TrimPrefix((&url.URL{Path: "/" + s}).String(), "/") }},
	{"Go url.URL fragment", func(s string) string { return strings.TrimPrefix((&url.URL{Fragment: s}).String(), "#") }},
	{"Go strconv.Quote", func(s string) string { return unquote(strconv.Quote(s)) }},
	{"Go strconv.QuoteToASCII", func(s string) string { return unquote(strconv.QuoteToASCII(s)) }},
	{"hex", func(s string) string { return hex.EncodeToString([]byte(s)) }},
	{"hex in capitals", func(s string) string { return strings.ToUpper(hex.EncodeToString([]byte(s))) }},
	{"base64", base64Of},
	{"base64 for URLs", func(s string) string { return base64.URLEncoding.EncodeToString([]byte(s)) }},
	{"base64 without padding", func(s string) string { return base64.RawStdEncoding.EncodeToString([]byte(s)) }},
	{"base64 for URLs without padding", func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }},

	{"Python html.escape", replace("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;")},
	{"Python xml.sax.saxutils.escape", replace("&", "&amp;", "<", "&lt;", ">", "&gt;")},
	{"Python xml.sax.saxutils.quoteattr", func(s string) string {
		s = replace("&", "&amp;", "<", "&lt;", ">", "&gt;", "\n", "&#10;", "\r", "&#13;", "\t", "&#9;")(s)
		if strings.Contains(s, "'") {
			s = strings.ReplaceAll(s, `"`, "&quot;")
		}
		return s
	}},
	{"Python urllib.parse.quote", percent("_.-~/", "%20", "%%%02X")},
	{"Python urllib.parse.quote, nothing safe", percent("_.-~", "%20", "%%%02X")},
	{"Python urllib.parse.quote_plus", percent("_.-~", "+", "%%%02X")},
	{"Python json.dumps", jsonWriter(``, `\u%04x`, false)},
	{"Python json.dumps, ensure_ascii=False", jsonWriter(``, `\u%04x`, true)},
	{"Python repr", pythonRepr},
	{"Python ascii", func(s string) string {
		return each(pythonRepr(s), func(r rune) string {
			switch {
			case r < 0x80:
				return string(r)
			case r < 0x100:
				return fmt.Sprintf(`\x%02x`, r)
			case r < 0x10000:
				return fmt.Sprintf(`\u%04x`, r)
			}
			return fmt.Sprintf(`\U%08x`, r)
		})
	}},
	{"Python repr of bytes", func(s string) string {
		var b strings.Builder
		for i := range len(s) {
			if s[i] < 0x80 {
				b.WriteByte(s[i])
			} else {
				b.WriteString("\x00" + string(rune(s[i]))) // marks a byte that pythonRepr shall not see as a letter
			}
		}
		return each(pythonRepr(strings.ReplaceAll(b.String(), "\x00", "")), func(r rune) string {
			if r < 0x80 {
				return string(r)
			}
			return fmt.Sprintf(`\x%02x`, r)
		})
	}},
	{"a shell's quotes", replace("'", `'\''`)},
	{"Python shlex.quote", replace("'", `'"'"'`)},

	{"PHP htmlspecialchars", replace("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#039;")},
	{"PHP htmlspecialchars, ENT_COMPAT", replace("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")},
	{"PHP htmlspecialchars, ENT_NOQUOTES", replace("&", "&amp;", "<", "&lt;", ">", "&gt;")},
	{"PHP htmlspecialchars, ENT_QUOTES | ENT_HTML5", namedXML},
	{"PHP htmlentities", func(s string) string {
		return each(replace("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#039;")(s), func(r rune) string {
			if name, ok := map[rune]string{0xe9: "eacute", 0xa3: "pound", 0x20ac: "euro"}[r]; ok {
				return "&" + name + ";"
			}
			return string(r)
		})
	}},
	{"PHP rawurlencode", percent("_.-~", "%20", "%%%02X")},
	{"PHP urlencode", percent("_.-", "+", "%%%02X")},
	{"PHP json_encode", phpJSON},
	{"PHP json_encode, JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE", jsonWriter(``, `\u%04x`, true)},
	{"PHP json_encode, JSON_HEX_*", jsonHex},
	{"PHP addslashes", replace(`\`, `\\`, "'", `\'`, `"`, `\"`)},
	{"PHP var_export", replace(`\`, `\\`, "'", `\'`)},

	{"JavaScript encodeURIComponent", percent("-_.!~*'()", "%20", "%%%02X")},
	{"JavaScript encodeURI", percent("-_.!~*'();/?:@&=+$,#", "%20", "%%%02X")},
	{"JavaScript URLSearchParams", percent("*-._", "+", "%%%02X")},
	{"JavaScript JSON.stringify", jsonWriter(``, `\u%04x`, true)},
	{"JavaScript escape", func(s string) string {
		return each(s, func(r rune) string {
			switch {
			case plain(r) || strings.ContainsRune("@*_+-./", r):
				return string(r)
			case r < 0x100:
				return fmt.Sprintf("%%%02X", r)
			}
			return inUnits(r, "%%u%04X")
		})
	}},
	{"lodash _.escape", replace("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")},
	{"older lodash _.escape", replace("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;", "`", "&#96;")},
	{"Mustache and Handlebars", replace("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;", "/", "&#x2F;",
		"`", "&#x60;", "=", "&#x3D;")},

	{"Java URLEncoder", percent(".-*_", "+", "%%%02X")},
	{"Java StringEscapeUtils.escapeJava", jsonWriter(``, `\u%04X`, false)},
	{"Java StringEscapeUtils.escapeXml", namedXML},
	{"Java Spring HtmlUtils.htmlEscape", replace("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")},
	{"Java Gson", jsonWriter(`<>&='`, `\u%04x`, true)},
	{"C# System.Text.Json", jsonWriter("<>&'\"+`", `\u%04X`, false)},

	{"Lua %q", replace(`\`, `\\`, `"`, `\"`, "\n", "\\\n", "\r", `\13`, "\t", `\9`)}, // where no digit follows
	{"Lua cjson", replace(`\`, `\\`, `"`, `\"`, "/", `\/`, "\t", `\t`, "\n", `\n`, "\r", `\r`, "\x7f", `\u007f`)},
	{"LuCI util.pcdata", replace("&", "&#38;", "<", "&#60;", ">", "&#62;", `"`, "&#34;", "'", "&#39;")},
	{"LuCI util.urlencode", percent("_.-~", "%20", "%%%02x")},

	{"C cJSON", jsonWriter(``, `\u%04x`, true)},
	{"C json-c", replace(`\`, `\\`, `"`, `\"`, "/", `\/`, "\t", `\t`, "\n", `\n`, "\r", `\r`)},
	{"C curl_easy_escape", percent("-._~", "%20", "%%%02X")},
	{"C++ nlohmann::json", jsonWriter(``, `\u%04x`, true)},
	{"C++ nlohmann::json, ensure_ascii", jsonWriter(``, `\u%04x`, false)},
	{"C++ boost::property_tree JSON", func(s string) string {
		var b strings.Builder
		for i := range len(s) {
			if s[i] < 0x80 {
				b.WriteString(replace(`\`, `\\`, `"`, `\"`, "/", `\/`, "\t", `\t`, "\n", `\n`, "\r", `\r`)(s[i : i+1]))
			} else {
				fmt.Fprintf(&b, `\u%04X`, s[i])
			}
		}
		return b.String()
	}},
	{"C++ boost::property_tree XML", namedXML},
	{"C++ bmcweb HTML", namedXML},
	{"nginx log", func(s string) string {
		var b strings.Builder
		for i := range len(s) {
			if c := s[i]; c < 0x20 || c > 0x7e || c == '"' || c == '\\' {
				fmt.Fprintf(&b, `\x%02X`, c)
			} else {
				b.WriteByte(c)
			}
		}
		return b.String()
	}},
	{"CSV", replace(`"`, `""`)},
	{"YAML and SQL quotes", replace("'", "''")},

	{"JSON in JSON", func(s string) string { return goJSON(goJSON(s)) }},
	{"JavaScript in JavaScript", func(s string) string { return template.JSEscapeString(template.JSEscapeString(s)) }},
	{"SQL in JavaScript", func(s string) string { return template.JSEscapeString(strings.ReplaceAll(s, "'", "''")) }},
	{"JSON in PHP's JSON", func(s string) string { return phpJSON(phpJSON(s)) }},
	{"HTML in Go's JSON", func(s string) string { return goJSON(html.EscapeString(s)) }},
	{"HTML in PHP's JSON", func(s string) string { return phpJSON(namedXML(s)) }},
	{"HTML in C#'s JSON", func(s string) string { return jsonWriter("<>&'\"+`", `\u%04X`, false)(html.EscapeString(s)) }},
	{"HTML in HTML", func(s string) string { return html.EscapeString(html.EscapeString(s)) }},
	{"JSON in HTML", func(s string) string { return html.EscapeString(goJSON(s)) }},
	{"JSON in PHP's HTML", func(s string) string {
		return replace("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#039;")(phpJSON(s))
	}},
	{"JSON in a query", func(s string) string { return url.QueryEscape(goJSON(s)) }},
	{"HTML in a path", func(s string) string { return url.PathEscape(html.EscapeString(s)) }},
	{"a query in a query", func(s string) string { return url.QueryEscape(url.QueryEscape(s)) }},
	{"a query in HTML", func(s string) string { return html.EscapeString(url.QueryEscape(s)) }},
	{"base64 in PHP's JSON", func(s string) string { return phpJSON(base64Of(s)) }},
	{"base64 in a query", func(s string) string { return url.QueryEscape(base64Of(s)) }},
}

func goJSON(s string) string {
	b, _ := json.Marshal(s)
	return unquote(string(b))
}

var (
	phpJSON = func(s string) string { return strings.ReplaceAll(jsonWriter(``, `\u%04x`, false)(s), "/", `\/`) }
	jsonHex = func(s string) string {
		return replace("&", `\u0026`, "'", `\u0027`, "<", `\u003C`, ">", `\u003E`)(quoteHex(s))
	}
	quoteHex = func(s string) string { return strings.ReplaceAll(phpJSON(s), `\"`, `\u0022`) }
	namedXML = replace("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
)

func base64Of(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func unquote(s string) string { return s[1 : len(s)-1] }

func replace(pairs ...string) func(string) string { return strings.NewReplacer(pairs...).Replace }

func plain(r rune) bool { return isLetter(r) || r >= '0' && r <= '9' }

func each(s string, f func(rune) string) string {
	var b strings.Builder
	for _, r := range s {
		b.WriteString(f(r))
	}
	return b.String()
}

func inUnits(r rune, format string) string {
	var b strings.Builder
	for _, u := range utf16.Encode([]rune{r}) {
		fmt.Fprintf(&b, format, u)
	}
	return b.String()
}

// percent escapes each byte but letters, digits and those of safe.
func percent(safe, space, format string) func(string) string {
	return func(s string) string {
		var b strings.Builder
		for i := range len(s) {
			switch c := s[i]; {
			case c < utf8.RuneSelf && plain(rune(c)) || strings.IndexByte(safe, c) >= 0:
				b.WriteByte(c)
			case c == ' ':
				b.WriteString(space)
			default:
				fmt.Fprintf(&b, format, c)
			}
		}
		return b.String()
	}
}

// jsonWriter escapes what JSON must, the characters of also by their number, and those past ASCII unless raw.
func jsonWriter(also, format string, raw bool) func(string) string {
	return func(s string) string {
		return each(s, func(r rune) string {
			short, ok := map[rune]string{'"': `\"`, '\\': `\\`, '\n': `\n`, '\r': `\r`, '\t': `\t`, '\b': `\b`, '\f': `\f`}[r]
			switch {
			case strings.ContainsRune(also, r):
				return inUnits(r, format)
			case ok:
				return short
			case r < 0x20 || r > 0x7e && !raw:
				return inUnits(r, format)
			}
			return string(r)
		})
	}
}

// pythonRepr escapes the single quote only if the text has quotes of both kinds, as it is in double quotes otherwise.
func pythonRepr(s string) string {
	s = replace(`\`, `\\`, "\n", `\n`, "\r", `\r`, "\t", `\t`)(s)
	if strings.Contains(s, "'") && strings.Contains(s, `"`) {
		s = strings.ReplaceAll(s, "'", `\'`)
	}
	return each(s, func(r rune) string {
		if r < 0x20 || r == 0x7f {
			return fmt.Sprintf(`\x%02x`, r)
		}
		return string(r)
	})
}

// specials are all characters that an encoder may treat unlike a letter, and some past ASCII, of two to four bytes.
const specials = " !\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~\t\u00e9\u00a3\u20ac\U0001f600"

// passwords are words with each of specials alone, at the start and the end, and with each pair of them.
func passwords(before, between, after string) []string {
	var out []string
	for _, a := range specials {
		out = append(out, before+between+string(a), string(a)+between+after)
		for _, b := range specials {
			out = append(out, before+string(a)+string(b)+after, before+string(a)+between+string(b)+after)
		}
	}
	return out
}

// TestEncoders holds that a password is replaced whole, and nothing beside it, as each of encoders writes it.
func TestEncoders(t *testing.T) {
	type cleaner interface{ String(string) string }
	for name, c := range map[string]struct {
		words []string
		of    func(string) cleaner
	}{
		"Scrub": {passwords("Pa9", "s7w", "Qz1xK"), func(pw string) cleaner {
			var s Scrub
			s.Add(pw)
			return &s
		}},
		"Common": {passwords("a", "b", "c"), func(pw string) cleaner {
			var c Common
			c.Add(pw)
			return &c
		}},
	} {
		t.Run(name, func(t *testing.T) {
			missed := map[string]string{}
			for _, pw := range c.words {
				s := c.of(pw)
				for _, e := range encoders {
					written := e.of(pw)
					in, want := "is ("+written+") now", "is ("+Redaction(len(written))+") now"
					if got := s.String(in); got != want && missed[e.name] == "" {
						missed[e.name] = fmt.Sprintf("%q became %q, want %q", in, got, want)
					}
				}
			}
			for name, m := range missed {
				t.Errorf("%s: %s", name, m)
			}
		})
	}
}

// TestBasicCredential holds that a password is replaced within the base64 of a user and it, whatever the user's length is. Of
// the base64 only those characters may stay that depend on what is beside the password.
func TestBasicCredential(t *testing.T) {
	for _, pw := range passwords("Pa9", "s7w", "Qz1xK") {
		var s Scrub
		s.Add(pw)
		for _, user := range []string{"", "a", "ad", "admin", "root"} {
			for _, tail := range []string{"", "\n", " x"} {
				enc := base64Of(user + ":" + pw + tail)
				got := s.String(enc)
				at := strings.Index(got, markerPrefix)
				if at < 0 || at > (8*(len(user)+1)+5)/6 || len(got)-at-MarkedAt(got[at:]) > (8*len(tail)+5)/6+3 {
					t.Fatalf("%q in base64 after %q became %q", pw, user, got)
				}
			}
		}
	}
}

// TestSpellings holds that maxWritten bounds what one character is written in where a digest is read back, and that the names of
// Latin-1 are those that HTML has.
func TestSpellings(t *testing.T) {
	for r := rune(1); r < 0x11000; r += 1 + r>>10 { // fewer of those that are alike
		if !utf8.ValidRune(r) {
			continue
		}
		raw := string(r)
		for _, w := range escapes(r, raw, plain(r)) {
			if len(w) > maxWritten*len(raw) && w != `'"'"'` {
				t.Errorf("%q may be written as %q, longer than %d", raw, w, maxWritten*len(raw))
			}
		}
	}
	for i, name := range latin1 {
		if got, want := html.UnescapeString("&"+name+";"), string(rune(0xa0+i)); got != want {
			t.Errorf("&%s; is %q in HTML, want %q", name, got, want)
		}
	}
	if len(latin1) != 0x60 {
		t.Errorf("%d names, want one for each from U+00A0 to U+00FF", len(latin1))
	}
}

// FuzzEncoders holds that a password is gone from a body where any of encoders wrote it, however the body is read.
func FuzzEncoders(f *testing.F) {
	for k := range encoders {
		f.Add("p@ss/w\"rd<&'%+\\\u00e91", "the ", " word", uint8(k), uint8(k))
	}
	f.Add("\U000b0c30", "0", "0", uint8(2), uint8('*')) // Go writes a letter it cannot print as \uB0C30, one digit too long
	f.Add("a%2541b", "%", "25", uint8(0), uint8(1))
	f.Fuzz(func(t *testing.T, pw, before, after string, which, step uint8) {
		if !utf8.ValidString(pw) || strings.Contains(pw, "\ufffd") || len(pw) < 4 || len(pw) > 64 {
			t.Skip()
		}
		for _, r := range pw {
			if r < 0x20 && r != '\t' || r == 0x7f || r > 0x7f && r < 0xa0 || r == 0xad || r == 0xfffe || r == 0xffff {
				t.Skip() // the rules above are not exact for these, or XML cannot hold them
			}
		}
		e := encoders[int(which)%len(encoders)]
		written := e.of(pw)
		if strings.Contains(before+after, written) || strings.Contains(before+Redaction(1)+after, written) {
			t.Skip()
		}
		var s Scrub
		s.Add(pw)
		body := before + written + after
		got, err := io.ReadAll(s.Reader(&chunked{b: []byte(body), step: int(step) + 1}))
		if err != nil || strings.Contains(string(got), written) || !Holds(string(got)) {
			t.Fatalf("%s: %q in %q became %q (%v)", e.name, pw, body, got, err)
		}
		if n := stands([]byte(before + after)); !Holds(before+after) && stands(got) != n+len(written) {
			t.Fatalf("%s: %q in %q became %q, which stands for %d bytes and not %d", e.name, pw, body, got, stands(got),
				n+len(written))
		}
	})
}
