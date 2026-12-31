// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"slices"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/redact/credential/internal/hook"
	"github.com/sineferro/libhootl/redact/texturl"
)

// read tells a test how many bytes are read, so that it can hold the work to the length of the input.
func read(bytes int) {
	if hook.Read != nil {
		hook.Read(bytes)
	}
}

// Headers returns the names of the headers whose whole value is a credential.
func Headers() []string { return slices.Clone(headers) }

var headers = []string{"X-Auth-Token", "Authorization", "Set-Cookie", "Cookie", "Proxy-Authorization", "X-CSRF-Token",
	"X-XSRF-Token", "X-Api-Key", "Api-Key", "X-Auth-Key"}

// Challenges returns the names of the headers that carry an authentication challenge or an answer to one. Some of their
// parameters are credentials, such as a nonce.
func Challenges() []string { return slices.Clone(challenges) }

var challenges = []string{"WWW-Authenticate", "Proxy-Authenticate", "Authentication-Info", "Proxy-Authentication-Info"}

// Logged returns the names whose values must never be in a log: all of Headers and Challenges, and "password". A logger replaces
// the value of an attribute with such a name, also inside of groups.
func Logged() []string { return slices.Concat(headers, challenges, []string{"password"}) }

// Header reports whether the header name is in Headers or in extra. Case does not matter.
func Header(name string, extra []string) bool {
	match := func(h string) bool { return strings.EqualFold(h, name) }
	return slices.ContainsFunc(headers, match) || slices.ContainsFunc(extra, match)
}

// Challenge reports whether the header name is in Challenges. Case does not matter.
func Challenge(name string) bool {
	return slices.ContainsFunc(challenges, func(h string) bool { return strings.EqualFold(h, name) })
}

// RedactHeader returns the value v of the header name as it may be shown. If the whole value is a credential, one redaction
// replaces it. If the header is a challenge, RedactChallenge redacts it. In any other, such as Location or Link, the logins of
// URLs are redacted, and what may be of one, and the value of a query that holds a URL with a login. The rest stays, such as a
// token in a query, and so does what is already a redaction. extra names more headers whose whole value is a credential.
func RedactHeader(name, v string, extra []string) string {
	switch {
	case Marked(v):
	case Header(name, extra):
		return Redaction(len(v))
	case Challenge(name):
		v, _, _ = RedactChallenge(name, v)
	default:
		return redactLogins(name, v)
	}
	return v
}

// authorities are the headers that hold a host alone, before which a login may stand.
var authorities = []string{"Host", "X-Forwarded-Host"}

func redactLogins(name, v string) string {
	if slices.ContainsFunc(authorities, func(h string) bool { return strings.EqualFold(h, name) }) {
		return strings.TrimPrefix(redactURLs("//"+v), "//")
	}
	return redactURLs(v)
}

func redactURLs(v string) string {
	var b strings.Builder
	last := 0
	for p := range texturl.In(v) {
		if holdsLogin(p, v, maxWithin) {
			b.WriteString(v[last:p.Start])
			b.WriteString(Redaction(p.End - p.Start))
			last = p.End
		}
	}
	b.WriteString(v[last:])
	return b.String()
}

// maxWithin is how many URLs are read that each stand in the query of the one before.
const maxWithin = 3

// holdsLogin says whether the part p of v may be of a login, or is the value of a query with a URL that has one.
func holdsLogin(p texturl.Part, v string, within int) bool {
	switch p.Kind {
	case texturl.User, texturl.Password, texturl.Unclear:
		return true
	case texturl.Value:
		in := p.Value(v)
		for q := range texturl.In(in) {
			if within > 0 && holdsLogin(q, in, within-1) {
				return true
			}
		}
	}
	return false
}

// Secrets returns the credentials in the value v of the header name, so that a Scrub can remove them from other places too. These
// are a token, the part of Authorization after its scheme, the values of cookies, and of a challenge the nonce, the opaque and
// the token68. In any other header, such as Location, they are the passwords of its URLs. The attributes of a cookie and the
// other parameters of a challenge, such as the realm, are not credentials. A value that is a redaction has none. extra names more
// headers whose whole value is a credential.
func Secrets(name, v string, extra []string) []string {
	switch {
	case Marked(v) || v == "":
		return nil
	case Challenge(name):
		_, _, s := RedactChallenge(name, v)
		return s
	case strings.EqualFold(name, "Set-Cookie"):
		first, _, _ := strings.Cut(v, ";")
		return cookieValue(nil, first)
	case strings.EqualFold(name, "Cookie"):
		var out []string
		for pair := range strings.SplitSeq(v, ";") {
			out = cookieValue(out, pair)
		}
		return out
	case strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "Proxy-Authorization"):
		if _, after, ok := strings.Cut(v, " "); ok && strings.TrimSpace(after) != "" {
			return []string{strings.TrimSpace(after)}
		}
		return []string{v}
	case Header(name, extra):
		return []string{v}
	}
	var out []string
	for p := range texturl.In(v) {
		if p.Kind == texturl.Password {
			out = append(out, p.Value(v))
		}
	}
	return out
}

func cookieValue(out []string, pair string) []string {
	pair = strings.TrimSpace(pair)
	if _, value, ok := strings.Cut(pair, "="); ok {
		pair = value
	}
	if pair = strings.Trim(pair, `"`); pair != "" {
		out = append(out, pair)
	}
	return out
}

// Redaction returns the text that replaces a secret of n bytes: "<redacted:n>".
func Redaction(n int) string { return "<redacted:" + strconv.Itoa(n) + ">" }

const markerPrefix = "<redacted:"

// maxMarker is the longest redaction: the prefix, the digits of the largest int and the closing bracket.
const maxMarker = len(markerPrefix) + 19 + 1

// Marked reports whether v is one redaction and nothing else, just as Redaction writes it.
func Marked(v string) bool {
	n, ok := strings.CutPrefix(v, markerPrefix)
	if n, ok2 := strings.CutSuffix(n, ">"); ok && ok2 && n != "" && strings.Trim(n, "0123456789") == "" &&
		(n == "0" || n[0] != '0') {
		_, err := strconv.Atoi(n)
		return err == nil
	}
	return false
}

// Redacted returns the length of the secret that the redaction v replaced. It returns false if v is not Marked.
func Redacted(v string) (int, bool) {
	if !Marked(v) {
		return 0, false
	}
	n, _ := strconv.Atoi(v[len(markerPrefix) : len(v)-1])
	return n, true
}

// Holds reports whether there is a redaction anywhere in v.
func Holds(v string) bool {
	for {
		i := strings.Index(v, markerPrefix)
		if i < 0 {
			return false
		}
		if MarkedAt(v[i:]) > 0 {
			return true
		}
		v = v[i+1:]
	}
}

// at returns v[i]. RedactChallenge reads only through it, so that each byte is counted.
func at(v string, i int) byte {
	read(1)
	return v[i]
}

// MarkedAt returns the length in bytes of the redaction at the start of v, or 0 if v does not start with one.
func MarkedAt(v string) int {
	if v == "" || v[0] != '<' {
		return 0
	}
	read(min(len(v), maxMarker))
	if end := strings.IndexByte(v[:min(len(v), maxMarker)], '>'); end > 0 && Marked(v[:end+1]) {
		return end + 1
	}
	return 0
}

func tchar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0
}

// secretParams are the challenge parameters whose values are bound to a session.
var secretParams = []string{"nonce", "opaque", "nextnonce", "rspauth"}

// RedactChallenge redacts v, the value of the challenge header name. It returns the new value, how many values it redacted, and
// those of them that are credentials.
//
// The schemes and the names of parameters stay. The value of every parameter and every other word is redacted, by its length
// without quotes. So is all that follows a place that cannot be read. A redaction that is already there stays.
//
// A word is a scheme only at the start of v or right after a comma. The two Info headers answer a challenge and have no schemes.
func RedactChallenge(name, v string) (string, int, []string) {
	schemes := !strings.EqualFold(name, "Authentication-Info") && !strings.EqualFold(name, "Proxy-Authentication-Info")
	var b strings.Builder
	var secrets []string
	n := 0
	redact := func(value string, secret bool) {
		if Marked(value) {
			b.WriteString(value)
			return
		}
		b.WriteString(Redaction(len(value)))
		n++
		if secret {
			secrets = append(secrets, value)
		}
	}
	space := func(c byte) bool { return c == ' ' || c == '\t' }
	scheme := schemes
	for i := 0; i < len(v); {
		if c := at(v, i); space(c) || c == ',' {
			if c == ',' {
				scheme = schemes
			}
			b.WriteByte(c)
			i++
			continue
		}
		if m := MarkedAt(v[i:]); m > 0 {
			b.WriteString(v[i : i+m])
			i, scheme = i+m, false
			continue
		}
		j := i
		for j < len(v) && tchar(at(v, j)) {
			j++
		}
		if j == i {
			redact(v[i:], false)
			break
		}
		k := j
		for k < len(v) && space(at(v, k)) {
			k++
		}
		param := k < len(v) && at(v, k) == '='
		if param {
			m := k + 1
			for m < len(v) && space(at(v, m)) {
				m++
			}
			param = m < len(v) && (tchar(at(v, m)) || at(v, m) == '"' || MarkedAt(v[m:]) > 0)
		}
		// A word is a scheme or a name only where it plainly ends: what runs on into it is a secret, as is a word
		// whose equals sign starts no value, such as token68's padding.
		ends := j == len(v) || space(at(v, j)) || at(v, j) == ',' || at(v, j) == '=' && param
		switch {
		case param:
		case scheme && ends:
			b.WriteString(v[i:j])
			i, scheme = j, false
			continue
		default:
			e := i
			for e < len(v) && !space(at(v, e)) && at(v, e) != ',' {
				e++
			}
			redact(v[i:e], true)
			i, scheme = e, false
			continue
		}
		// A parameter: its name, the equals sign, then a quoted string or a token.
		secret := slices.ContainsFunc(secretParams, func(p string) bool { return strings.EqualFold(p, v[i:j]) })
		b.WriteString(v[i : k+1])
		i = k + 1
		for i < len(v) && (at(v, i) == ' ' || at(v, i) == '\t') {
			b.WriteByte(at(v, i))
			i++
		}
		if i < len(v) && at(v, i) == '"' {
			var inner strings.Builder
			end := i + 1
			for ; end < len(v) && at(v, end) != '"'; end++ {
				if at(v, end) == '\\' && end+1 < len(v) {
					end++
				}
				inner.WriteByte(at(v, end))
			}
			b.WriteByte('"')
			redact(inner.String(), secret)
			if end < len(v) {
				b.WriteByte('"')
			}
			i = min(end+1, len(v))
		} else {
			end := i
			for end < len(v) && at(v, end) != ',' && at(v, end) != ' ' && at(v, end) != '\t' {
				end++
			}
			if end > i {
				redact(v[i:end], secret)
			}
			i = end
		}
		scheme = false
	}
	return b.String(), n, secrets
}
