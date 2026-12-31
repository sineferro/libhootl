// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestHeader(t *testing.T) {
	for name, want := range map[string]bool{"X-Auth-Token": true, "x-auth-token": true, "AUTHORIZATION": true,
		"Set-Cookie": true, "cookie": true, "Proxy-Authorization": true, "x-csrf-token": true,
		"X-XSRF-Token": true, "x-xsrf-token": true, "X-Api-Key": true, "api-key": true, "X-Auth-Key": true,
		"Content-Type": false, "X-Api-Key-Hint": false,
		"X-Auth-Token-Hint": false, "WWW-Authenticate": false, "": false} {
		if got := Header(name, nil); got != want {
			t.Errorf("Header(%q) = %v, want %v", name, got, want)
		}
	}
	if !Header("X-Vendor-Key", []string{"x-vendor-key"}) || Header("X-Vendor-Key", nil) {
		t.Error("a header a rule file names is not taken, or one it does not is")
	}
}

func TestChallenge(t *testing.T) {
	for name, want := range map[string]bool{"WWW-Authenticate": true, "proxy-authenticate": true, "Authentication-Info": true,
		"proxy-authentication-info": true, "Authorization": false} {
		if got := Challenge(name); got != want {
			t.Errorf("Challenge(%q) = %v, want %v", name, got, want)
		}
	}
	for in, c := range map[string]struct {
		out     string
		n       int
		secrets []string
	}{
		`Basic realm="RvRealm1"`: {`Basic realm="<redacted:8>"`, 1, nil},
		`Digest realm="r", NONCE="n0nceVal7", opaque=0paque1, qop="auth"`: {
			`Digest realm="<redacted:1>", NONCE="<redacted:9>", opaque=<redacted:7>, qop="<redacted:4>"`, 4,
			[]string{"n0nceVal7", "0paque1"}},
		`Bearer realm="a\"b", error="invalid_token", Basic realm="x"`: {
			`Bearer realm="<redacted:3>", error="<redacted:13>", Basic realm="<redacted:1>"`, 3, nil},
		`nextnonce="n3xt", rspauth="r5pa", qop=auth`: {
			`nextnonce="<redacted:4>", rspauth="<redacted:4>", qop=<redacted:4>`, 3, []string{"n3xt", "r5pa"}},
		`Negotiate YIIGtoken68==`: {`Negotiate <redacted:13>`, 1, []string{"YIIGtoken68=="}},
		`Basic`:                   {`Basic`, 0, nil},
		`Negotiate <redacted:13>, Basic realm="x"`: {
			`Negotiate <redacted:13>, Basic realm="<redacted:1>"`, 1, nil},
		`Basic realm="<redacted:3>", Bearer error=<redacted:5>`: {
			`Basic realm="<redacted:3>", Bearer error=<redacted:5>`, 0, nil},
		`Basic realm="<redacted:3>x"`: {`Basic realm="<redacted:13>"`, 1, nil},
		`NTLM, Negotiate`:             {`NTLM, Negotiate`, 0, nil},
		// A word is a scheme only at the start or after a comma: anywhere else it is a secret, padded or bare.
		`Bearer s3cretTok x`:      {`Bearer <redacted:9> <redacted:1>`, 2, []string{"s3cretTok", "x"}},
		`Negotiate s3cret== x`:    {`Negotiate <redacted:8> <redacted:1>`, 2, []string{"s3cret==", "x"}},
		`Bearer <redacted:3>s3cr`: {`Bearer <redacted:3><redacted:4>`, 1, []string{"s3cr"}},
		`Digest realm=r s3cr==`:   {`Digest realm=<redacted:1> <redacted:6>`, 2, []string{"s3cr=="}},
		`Basic realm=r, Bearer`:   {`Basic realm=<redacted:1>, Bearer`, 1, nil},
		// A scheme or a name is a word followed by a space, a comma, an equals sign or the end; any other word is a
		// secret, whatever follows it.
		`s3cretAAA/bbb==`:            {`<redacted:15>`, 1, []string{"s3cretAAA/bbb=="}},
		`Negotiate, s3cretAAA/bbb==`: {`Negotiate, <redacted:15>`, 1, []string{"s3cretAAA/bbb=="}},
		`s3cretAAA<redacted:1>`:      {`<redacted:21>`, 1, []string{"s3cretAAA<redacted:1>"}},
		`Basic realm/x="y"`:          {`Basic <redacted:11>`, 1, []string{`realm/x="y"`}},
		// An equals sign ends a name only where a value follows it.
		`s3cr3tAb==`:     {`<redacted:10>`, 1, []string{"s3cr3tAb=="}},
		`Basic realm= x`: {`Basic realm= <redacted:1>`, 1, nil},
		// A secret holds a scheme's place: a word after it is a secret too.
		`s3cr3tAb== x`: {`<redacted:10> <redacted:1>`, 2, []string{"s3cr3tAb==", "x"}},
	} {
		out, n, secrets := RedactChallenge("WWW-Authenticate", in)
		if out != c.out || n != c.n || !slices.Equal(secrets, c.secrets) {
			t.Errorf("RedactChallenge(%q) = %q, %d, %q; want %q, %d, %q", in, out, n, secrets, c.out, c.n, c.secrets)
		}
	}
}

func TestRedactHeader(t *testing.T) {
	for _, c := range []struct{ name, v, want string }{
		{"x-auth-token", "tokQ7fK2mZp9", "<redacted:12>"},
		{"X-Vendor-Key", "vendorK3y8", "<redacted:10>"},
		{"WWW-Authenticate", `Digest realm="lab", nonce="n0nce"`, `Digest realm="<redacted:3>", nonce="<redacted:5>"`},
		{"Authentication-Info", "s3cretInfo", "<redacted:10>"},
		{"Content-Type", "application/json", "application/json"},
		{"Location", `https://RV\rv:ta"ll-1@h/a?b=c`, `https://<redacted:5>:<redacted:7>@h/a?b=c`},
		{"content-location", "//rv@h/a", "//<redacted:2>@h/a"},
		{"Referer", "smb://rv:4471/tall-1@h/a", "smb://<redacted:14>@h/a"},
		{"Location", "https://rv:P@ss/word@h/a", "https://<redacted:12>@h/a"},
		{"Location", "https://rv@h:8443/logo@x.example", "https://<redacted:14>@x.example"},
		{"Location", "https://rv@h:8443/logo@2x.png", "https://<redacted:2>@h:8443/logo@2x.png"},
		{"Location", "rv:tall-1@h/a", "<redacted:9>@h/a"},
		{"Location", "https:/rv:tall-1@h/a", "https:/<redacted:2>:<redacted:6>@h/a"},
		{"Location", "/login?a=b&next=https%3A%2F%2Frv%3Atall-1%40h%2Fa", "/login?a=b&next=<redacted:33>"},
		{"Location", "/login?next=https%253A%252F%252Frv%253Atall-1%2540h", "/login?next=<redacted:39>"},
		{"Location", "https:///rv:tall-1@h", "https:///<redacted:2>:<redacted:6>@h"},
		{"Via", "1.1 rv:tall-1@h:3128", "1.1 <redacted:9>@h:3128"},
		{"Host", "rv:tall-1@h", "<redacted:2>:<redacted:6>@h"},
		{"x-forwarded-host", "rv:tall-1@h", "<redacted:2>:<redacted:6>@h"},
		{"Host", "h.example:8443", "h.example:8443"},
		{"Link", `<https://rv:tall-1@h/a>; rel="x", <https://rv:tall-1@h/b>`,
			`<https://<redacted:2>:<redacted:6>@h/a>; rel="x", <https://<redacted:2>:<redacted:6>@h/b>`},
		{"Refresh", "0; url=https://rv:tall-1@h/a", "0; url=https://<redacted:2>:<redacted:6>@h/a"},
		{"Location", "https://<redacted:2>:<redacted:6>@h/a", "https://<redacted:2>:<redacted:6>@h/a"},
		{"Location", "/redfish/v1/Systems/a@b?c=d", "/redfish/v1/Systems/a@b?c=d"},
		{"X-Auth-Token", "", "<redacted:0>"},
		{"X-Auth-Token", "<redacted:12>", "<redacted:12>"},
		{"X-Auth-Token", "<redacted:12>x", "<redacted:14>"},
	} {
		if got := RedactHeader(c.name, c.v, []string{"x-vendor-key"}); got != c.want {
			t.Errorf("%s: %q became %q, want %q", c.name, c.v, got, c.want)
		} else if again := RedactHeader(c.name, got, []string{"x-vendor-key"}); again != got && !strings.HasSuffix(c.v, ">x") {
			t.Errorf("%s: %q became %q the second time", c.name, got, again)
		}
	}
	if got := RedactHeader("X-Vendor-Key", "v", nil); got != "v" {
		t.Errorf("a header that nobody named became %q", got)
	}
	// Named twice, a challenge is a credential as a whole.
	if got := RedactHeader("WWW-Authenticate", "Basic", []string{"WWW-Authenticate"}); got != "<redacted:5>" {
		t.Errorf("a challenge that extra names became %q", got)
	}
}

func TestSecrets(t *testing.T) {
	extra := []string{"X-Vendor-Key"}
	for _, c := range []struct {
		name, value string
		want        []string
	}{
		{"X-Auth-Token", "tokQ7fK2mZp9", []string{"tokQ7fK2mZp9"}},
		{"X-CSRF-Token", "csrf1", []string{"csrf1"}},
		{"x-vendor-key", "vendorK3y8", []string{"vendorK3y8"}},
		{"Authorization", "Basic YWRtaW46aHVudGVyMg==", []string{"YWRtaW46aHVudGVyMg=="}},
		{"Proxy-Authorization", "tokenOnly9", []string{"tokenOnly9"}},
		{"Set-Cookie", "sid=abc; Path=/redfish/v1; Domain=Synthetic.Node.01; Expires=Wed, 21 Oct 2026", []string{"abc"}},
		{"Set-Cookie", "bare7Value", []string{"bare7Value"}},
		{"Cookie", "a=one1; b=two2", []string{"one1", "two2"}},
		{"WWW-Authenticate", `Digest realm="SYN-Unit Q7700", nonce="n0nce", qop="auth"`, []string{"n0nce"}},
		{"Content-Type", "application/json", nil},
		{"Location", "https://rv:tall%2F1@h/a, https://<redacted:2>:<redacted:6>@h/a", []string{"tall/1"}},
		{"X-Auth-Token", "<redacted:12>", nil},
		{"Set-Cookie", "<redacted:5>", nil},
		{"X-Auth-Token", "<redacted:5>x", []string{"<redacted:5>x"}},
		// The info headers answer a challenge, so hold no scheme: a bare word in them is a secret.
		{"Authentication-Info", "s3cretInfo", []string{"s3cretInfo"}},
		{"proxy-authentication-info", `s3cr, nextnonce="n3xt"`, []string{"s3cr", "n3xt"}},
		{"WWW-Authenticate", "Bearer", nil},
		{"X-Api-Key", "k3yApi", []string{"k3yApi"}},
		{"api-key", "k3yApi", []string{"k3yApi"}},
		{"X-Auth-Key", "k3yAuth", []string{"k3yAuth"}},
	} {
		if got := Secrets(c.name, c.value, extra); !slices.Equal(got, c.want) {
			t.Errorf("Secrets(%q, %q) = %q, want %q", c.name, c.value, got, c.want)
		}
	}
}

func TestMarked(t *testing.T) {
	// A length is written as Redaction writes it, with no leading zero, so MarkedAt can read any to its end.
	for v, want := range map[string]bool{"<redacted:0>": true, "<redacted:123>": true, "<redacted:5>x": false,
		"<redacted:007>": false, "<redacted:00>": false, "<redacted:" + strings.Repeat("0", 20) + ">": false,
		"<redacted:>": false, "<redacted:-1>": false, "<redacted:+1>": false, "redacted:5": false, "": false} {
		if got := Marked(v); got != want {
			t.Errorf("Marked(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestRedacted(t *testing.T) {
	for v, want := range map[string]int{"<redacted:0>": 0, "<redacted:123>": 123, "<redacted:007>": -1, "x": -1} {
		n, ok := Redacted(v)
		if ok != (want >= 0) || ok && n != want {
			t.Errorf("Redacted(%q) = %d, %v, want %d", v, n, ok, want)
		}
	}
}

func TestRedaction(t *testing.T) {
	for n, want := range map[int]string{0: "<redacted:0>", 7: "<redacted:7>", 1 << 20: "<redacted:1048576>"} {
		got := Redaction(n)
		if got != want || !Marked(got) {
			t.Errorf("Redaction(%d) = %q, want %q, which Marked reads as one", n, got, want)
		}
	}
	for _, name := range append(Headers(), Challenges()...) {
		if !slices.Contains(Logged(), name) {
			t.Errorf("Logged lacks %s", name)
		}
	}
	if !slices.Contains(Logged(), "password") {
		t.Error("Logged lacks password")
	}
}

func TestMarkedAt(t *testing.T) {
	for in, want := range map[string]int{
		"<redacted:7>": 12, "<redacted:7>tail": 12, "<redacted:0012>x": 0, "<redacted:>": 0, "<redacted:7": 0,
		"<redacted:7x>": 0, "<redacted>": 0, "\x20<redacted:7>": 0, "": 0, "<": 0,
		"<redacted:" + strings.Repeat("9", 20) + ">": 0,
		"<redacted:" + strings.Repeat("9", 19) + ">": 0, "<redacted:" + strings.Repeat("0", 20) + ">": 0,
		"<redacted:" + strings.Repeat("9", 18) + ">": 29,
	} {
		if got := MarkedAt(in); got != want {
			t.Errorf("MarkedAt(%.45q) = %d, want %d", in, got, want)
		}
	}
}

func TestHolds(t *testing.T) {
	for in, want := range map[string]bool{
		"/redfish/v1/Accounts/<redacted:5>": true, "<redacted:5>": true, "a<redacted:<redacted:5>b": true,
		"<redacted:5x><redacted:12>": true, "/redfish/v1/Accounts/admin": false, "<redacted:05>": false,
		"<redacted:>/<redacted:x>": false, "redacted:5>": false, "": false,
	} {
		if got := Holds(in); got != want {
			t.Errorf("Holds(%q) = %t, want %t", in, got, want)
		}
	}
}

func FuzzRedactChallenge(f *testing.F) {
	for _, s := range []string{`Basic realm="RvRealm1"`, `Digest realm="r", nonce="n0nceVal7", opaque=0paque1, qop="auth"`,
		`Bearer realm="a\"b", error="invalid_token", Basic realm="x"`, `Negotiate YIIGtoken68==`, `NTLM, Negotiate`,
		`Negotiate <redacted:13>, Basic realm="x"`, `realm="open`, `=`, `Basic realm = x`, `Bearer s3cretTok x`,
		`Negotiate s3cret== x`, `Bearer <redacted:3>s3cr`, `Digest realm=r s3cr==`, `s3cr, nextnonce="n3xt"`,
		`0=`, `s3cr3t==`, `0= 0`, `0" 0`} {
		f.Add(s, false)
		f.Add(s, true)
	}
	f.Fuzz(func(t *testing.T, v string, info bool) {
		name := "WWW-Authenticate"
		if info {
			name = "Authentication-Info"
		}
		out, n, secrets := RedactChallenge(name, v)
		again, more, still := RedactChallenge(name, out)
		if again != out || more != 0 || len(still) != 0 {
			t.Fatalf("redacting %q again gave %q, %d and %q", out, again, more, still)
		}
		for _, x := range secrets {
			if len(x) > len(v) {
				t.Fatalf("a value %q longer than the header %q", x, v)
			}
		}
		if len(secrets) > n || strings.Count(out, "<redacted:") < n {
			t.Fatalf("%q marks fewer than the %d redacted, or of them %d are secrets", out, n, len(secrets))
		}
		if strings.Contains(v, "\x01") {
			return // the shape's own stand-in for a redaction
		}
		grammar := challengeShape
		if info {
			grammar = infoShape
		}
		for part := range strings.SplitSeq(shapeOf(out), ",") {
			if !grammar.MatchString(part) {
				t.Fatalf("%s: %q became %q, whose part %q keeps a word that is neither a scheme nor a name", name, v, out, part)
			}
		}
	})
}

// What may survive a redaction, each redaction standing as \x01: in each comma-separated part, a scheme at its start,
// then parameter names each before its equals sign, redactions, and blanks.
var (
	shapeWord      = "[!#$%&'*+.^_`|~0-9A-Za-z-]+"
	shapeItems     = `(?:` + shapeWord + `[ \t]*=[ \t]*(?:"\x01"?|\x01)|\x01|[ \t])*`
	challengeShape = regexp.MustCompile(`^[ \t]*(?:` + shapeWord + `(?:[ \t]|$))?` + shapeItems + `$`)
	infoShape      = regexp.MustCompile(`^` + shapeItems + `$`)
)

// shapeOf is out with each redaction replaced by \x01.
func shapeOf(out string) string {
	var b strings.Builder
	for i := 0; i < len(out); {
		if m := MarkedAt(out[i:]); m > 0 {
			b.WriteByte(1)
			i += m
			continue
		}
		b.WriteByte(out[i])
		i++
	}
	return b.String()
}

// FuzzMarked holds the two readings of a redaction to one: a value is one redaction just when one runs to its end.
func FuzzMarked(f *testing.F) {
	for _, s := range []string{"<redacted:0>", "<redacted:12>", "<redacted:012>", "<redacted:" + strings.Repeat("0", 20) + ">",
		"<redacted:9223372036854775807>", "<redacted:9223372036854775808>", "<redacted:5>x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, v string) {
		if Marked(v) != (MarkedAt(v) == len(v) && v != "") {
			t.Fatalf("Marked(%q) = %v, MarkedAt = %d", v, Marked(v), MarkedAt(v))
		}
	})
}
