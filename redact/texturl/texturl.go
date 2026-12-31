// SPDX-License-Identifier: BSD-3-Clause

// Package texturl finds the URLs in a text, such as a line of a log, and tells where each of their parts is: hosts, logins,
// the segments of paths and the values of queries. It changes nothing and does not say what is a secret. That is for the
// caller.
//
// A URL starts with a scheme and two slashes. At the start of a word, or after a sign such as a quote, it may also be a share
// (//host/path), an export (host.example:/path) or a path alone (/path). One slash and more than two are read as two where
// that is plain, as programs that clean a path change their number.
//
// Without a scheme, user:password@host is read for its login too, whatever follows the host. So is a URL whose signs are
// escaped, as %3A, &#58;, \u003a or \x3a, once or more, whether all of them or only those of the login.
//
// People and programs write logins into URLs as they are, without the escapes that a URL needs. So a password may hold any
// sign, also one that ends a URL. Where the login is plain in spite of that, all of it is the user and the password. Where it
// is not, all that may be of the login is one part that is Unclear, from where the login would start to its last @, and what
// follows is read as the host. A caller that hides the User, the Password and the Unclear parts hides the login. One that
// knows an Unclear text to be no login reads it with Settled.
//
// A login may be cut off, and may go on in the next line. Where one ends with its line, the first word of the next is Unclear
// with it, up to its last @ or whole. More of the login may stand behind that, such as after what a log writes before each
// line.
//
// Some logins look like something else that is common, and are not told. A port here is up to five digits, or what a program
// writes for one: -1, null, undefined, none, nil, NaN, the word port, or a variable such as {port} or $PORT.
//
//   - a login that was cut off within or right behind what is a port then, as in https://ops:4471. So is one whose password is
//     a port and then a blank, or a quote and another sign, as in https://bmc:443/a b@c
//   - a password with an @ and later a blank, neither escaped, as in smb://ops:P@ss for all@nas/a: it may be left whole or in
//     part
//   - a password of an @ or a port, and later a sign, a name and = as in a query. The value alone is a part
//   - behind a name with a dot, also a password of a port and then /, ? or a line end as code writes it, \n; one that starts
//     with a blank; one that has a slash or a quote and then a blank; and one with two slashes in it
//   - a password in which something looks like the end of the URL, and more follows: a sign, a scheme and two slashes, or two
//     slashes with a comma, a quote or a blank before them; a quote with a second one behind it; a tag such as </a>; or an @,
//     and then a quote
//   - a password with a blank whose @ is more than 128 bytes away, or in the next line but not in its first word
//   - a password that starts with a port and /redfish/v1/
//   - without a scheme: a password with a slash or a blank, one of more than 128 bytes, one that is cut off, broken over two
//     lines or escaped, digits behind a colon and digits, as of a time, and, if nothing follows the host, an account by the
//     name of a label, as in from:rv@h.example
package texturl

import (
	"iter"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Kind says what a part of a URL is.
type Kind uint8

// The kinds of parts.
const (
	// Host is a host without its port. An address of IPv6 has its brackets.
	Host Kind = iota + 1
	// User is the name of an account, with its domain if there is one, as in DOMAIN\user.
	User
	// Password is what follows the first colon of a login.
	Password
	// Value is the value of a query, of a fragment or of a parameter in a path. A query without any equals sign is one value.
	Value
	// Segment is what stands between two slashes of a path.
	Segment
	// Unclear is all that may be of a login. It may as well be something else, such as a host, its port and a path with an @ in
	// it. If an @ follows it, the next part is the host behind that. The host is in it where that may be of the password too.
	Unclear
)

// Part is a part of a URL. It is never empty.
type Part struct {
	Start, End int // where it is in the text, from its first byte to the one after its last
	Kind       Kind
	Name       string // of a Value, as written in the text. It is empty if there is none
	Relative   bool   // whether this is a Value in the query of a URL that is a path alone
}

// Value returns the part of text that p is, with its percent escapes undone, and the plus signs of a Value. If an escape is
// broken, all of them stay. Escapes of other kinds stay too, such as those of a URL that stands in JSON.
func (p Part) Value(text string) string {
	v := text[p.Start:p.End]
	if p.Kind == Value {
		v = strings.ReplaceAll(v, "+", " ")
	}
	if plain, err := url.PathUnescape(v); err == nil {
		return plain
	}
	return v
}

// In returns the parts of all URLs in text, in order. No two overlap. The work grows with the length of the text, whatever is
// in it.
func In(text string) iter.Seq[Part] { return Settled(text, nil) }

// Settled is In for a caller that knows of some texts that they are of no login. Where In gives a part as Unclear and noLogin
// says so of its text, the URL is read without that login, so that its host, its path and its query are parts as in any other.
// If there is a login after all, they hold what is of it.
func Settled(text string, noLogin func(unclear string) bool) iter.Seq[Part] {
	return func(yield func(Part) bool) {
		escapes := strings.IndexByte(text, '%') >= 0 || strings.IndexByte(text, '&') >= 0 || strings.IndexByte(text, '\\') >= 0
		if !escapes && strings.IndexByte(text, '/') < 0 && strings.IndexByte(text, '@') < 0 {
			return // no URL is without any
		}
		if escapes {
			if c := (&coded{t: text, yield: yield, noLogin: noLogin}); c.next() {
				r := reader{t: text, yield: c.part, noLogin: noLogin}
				if r.all(); !r.done {
					c.before(len(text) + 1)
				}
				return
			}
		}
		(&reader{t: text, yield: yield, noLogin: noLogin}).all()
	}
}

const (
	blanks = " \t\r\n"
	// tokenStart are the bytes after which a share, an export or a path may start.
	tokenStart = blanks + "\"'(<[=,;"
	// hostEnd are the bytes that end a host in a text, beside those that end it in a URL.
	hostEnd = "),;]"
	// stops end a URL wherever they stand, but in a login.
	stops   = "\"'<>\\"
	pathEnd = ";?#" + stops
	urlEnd  = "/?#" + stops

	alphanumeric = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	schemeSet    = alphanumeric + "+-."
	hostSet      = alphanumeric + "-_."
)

func is(set string, c byte) bool { return strings.IndexByte(set, c) >= 0 }

func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

type form uint8

const (
	authority form = iota // a host after two slashes
	export                // a host before a colon and a slash
	path                  // no host
	escaped               // a host after slashes that are escaped, or are backslashes: read for its login alone
	noScheme              // a login and a host, with neither a scheme nor slashes
)

// start is where a URL starts, and where what follows its slashes does.
type start struct {
	from, auth int
	form       form
	scheme     bool
	at         int // the @ of noScheme
}

type reader struct {
	t     string
	yield func(Part) bool
	done  bool

	noLogin func(string) bool // or nil

	work int // the bytes that were looked at, those looked at again included, for a test

	// The word that is read, and how far starts were looked for in it.
	word, end, k int
	some         bool // a URL started in it
	open         bool // a query or a fragment is open at k
	floor        int  // no scheme starts before it
	pem          bool // the word is in a PEM block

	ahead ahead
	rest  int // where the host of a login starts that began in a word before, or 0
	next  int // where the word starts that is read next, if a login went on past the end of its word
}

func (r *reader) all() {
	t := r.t
	block := 0 // the end of the last PEM block that starts before the word
	pem := r.pemStart(0)
	for w := 0; w < len(t) && !r.done; {
		if is(blanks, t[w]) {
			w++
			continue
		}
		end := r.until(w, len(t), blanks, false)
		for pem <= w {
			block = pem + len(pemBlock.FindString(t[pem:]))
			pem = r.pemStart(max(block, pem+1))
		}
		r.word, r.end, r.k, r.floor = w, end, w, w
		r.some, r.open, r.pem, r.ahead = false, false, end <= block, ahead{}
		r.urls()
		w = max(end, r.next)
	}
}

// pemBlock is a block of PEM up to the first line that is not of it, as its end may be missing.
var pemBlock = regexp.MustCompile(`^-----BEGIN [A-Z0-9 ]+-----(?:\s+[A-Z][A-Za-z\-]*: [\w,\-]+)*` +
	`(?:\s*[\r\n]\s*[A-Za-z0-9+/=]+|\s+[A-Za-z0-9+/=]{16,})*`)

func (r *reader) pemStart(from int) int {
	if from < len(r.t) {
		if i := strings.Index(r.t[from:], "-----BEGIN "); i >= 0 {
			return from + i
		}
	}
	return len(r.t) + 1
}

// urls reads the URLs of the word. Each ends where the next one starts, which may be in its query, and that goes on then.
func (r *reader) urls() {
	open, relative := false, false
	var st start
	var a login
	ok := r.rest > 0
	if ok {
		st, a = start{from: r.word, auth: r.word, scheme: true}, login{host: r.word, end: r.word}
		r.rest, r.k, r.some = 0, r.word+1, true
	} else if st, ok = r.nextStart(); ok {
		a = r.login(st, open)
	}
	for ok && !r.done {
		if a.end > st.auth {
			if a.end > r.end {
				r.next, r.rest = a.end, max(a.host, 0)
				return
			}
			r.k, r.floor = max(r.k, a.end), a.end
		}
		next, more := r.nextStart()
		limit := r.end
		if more {
			limit = next.from
		}
		switch {
		case a.host < 0:
		case st.form == escaped:
			r.host(a, limit)
		default:
			if !open {
				relative = st.form == path
			}
			open = r.url(st, a, limit, open, relative)
		}
		if st, ok = next, more; ok {
			a = r.login(st, open)
		}
	}
}

// nextStart is the next URL that starts in the word.
func (r *reader) nextStart() (start, bool) {
	t, end := r.t, r.end
	for ; r.k < end; r.k++ {
		k := r.k
		r.work++
		switch {
		case is(stops, t[k]):
			r.open = false
			continue
		case r.some && (t[k] == '?' || t[k] == '#'):
			// A path that starts in a query or a fragment is a value of it.
			r.open = true
			continue
		}
		first := k == r.word || is(tokenStart, t[k-1])
		switch {
		case t[k] == ':' && k > r.word && is(alphanumeric, t[k-1]):
			if st, ok := r.schemed(k); ok {
				return r.starts(st, st.auth)
			}
		case !first:
		case strings.HasPrefix(t[k:end], "//"):
			if k == r.word && r.pem { // base64 may start so
				r.k++
				continue
			}
			return r.starts(start{from: k, auth: k + 2}, k+2)
		case t[k] == '/':
			if !r.open {
				return r.starts(start{from: k, auth: k, form: path}, k+1)
			}
		default:
			h := k
			for h < end && is(hostSet, t[h]) {
				h++
			}
			r.work += h - k
			if h == k {
				continue
			}
			if h < end && is(":\\@%+", t[h]) {
				if at := r.withoutScheme(k); at > 0 {
					return r.starts(start{from: k, auth: k, form: noScheme, at: at}, at+1)
				}
			}
			r.k = h - 1
			if strings.HasPrefix(t[h:end], ":/") && !strings.HasPrefix(t[h:end], "://") && strings.IndexByte(t[k:h], '.') >= 0 {
				return r.starts(start{from: k, auth: k, form: export}, h)
			}
		}
	}
	return start{}, false
}

// schemed is the URL whose scheme ends at the colon at k.
func (r *reader) schemed(k int) (start, bool) {
	rest := r.t[k+1 : r.end]
	if rest == "" || !is("/\\&", rest[0]) {
		return start{}, false
	}
	from := k
	for from > r.floor && is(schemeSet, r.t[from-1]) {
		from--
	}
	r.work += k - from
	for from < k && !isLetter(r.t[from]) {
		from++
	}
	if from == k {
		return start{}, false
	}
	n := len(rest) - len(strings.TrimLeft(rest, "/"))
	web := n != 2 && webScheme.MatchString(r.t[from:k])
	switch {
	case n == 1 && !web && (strings.IndexByte(r.t[from:k], '.') >= 0 || !r.named(k+2, false)):
		return start{}, false
	case n > 0: // what cleans a path makes one slash of two
		if n > 2 && !web && !r.named(k+1+n, true) {
			n = 2
		}
		return start{from: from, auth: k + 1 + n, scheme: true}, true
	}
	if n := len(escapedSlashes.FindString(rest[:min(len(rest), maxAway)])); n > 0 {
		return start{from: k + 1, auth: k + 1 + n, form: escaped, scheme: true}, true
	}
	if n := len(rest) - len(strings.TrimLeft(rest, `\`)); n >= 2 && (web || r.named(k+1+n, true)) {
		return start{from: k + 1, auth: k + 1 + n, form: escaped, scheme: true}, true
	}
	return start{}, false
}

func (r *reader) starts(st start, k int) (start, bool) {
	r.k, r.floor = k, st.auth
	if r.some = r.some || st.form != escaped; st.form == escaped {
		r.open = false
	}
	return st, true
}

var (
	// escapedSlashes are two slashes as JSON, a program's text or HTML escapes them.
	escapedSlashes = regexp.MustCompile(`^(?:\\+(?:/|u002[fF]|x2[fF])|&(?:#(?:[xX]2[fF]|47)|sol);){2}`)
	// webScheme is a scheme that is no host, as nfs may be in nfs:/a.
	webScheme = regexp.MustCompile(`^(?i:https?|ftps|sftp|smb|cifs|wss?|socks[45]h?)$`)
)

// host gives the host of an authority up to limit. It returns where the authority ends.
func (r *reader) host(a login, limit int) int {
	end := r.until(a.host, max(a.host, limit), urlEnd, a.query)
	h := r.t[a.host:end]
	if strings.HasPrefix(h, "[") {
		if i := strings.IndexByte(h, ']'); i > 0 {
			h = h[:i+1]
		}
	} else {
		if i := strings.IndexAny(h, hostEnd); i >= 0 {
			h = h[:i]
		}
		h = strings.TrimRight(h, ".:")
		if s := siteOf(h); !s.bare {
			h = s.name
		}
	}
	r.give(a.host, a.host+len(h), Host)
	return end
}

// url gives the parts of the URL st behind its login, up to limit. inQuery says that it starts in the query of another, and
// relative that the first of these is a path alone. It returns whether a query is open at limit.
func (r *reader) url(st start, a login, limit int, inQuery, relative bool) bool {
	t, at := r.t, st.auth
	switch st.form {
	case authority, noScheme:
		at = r.host(a, limit)
	case export:
		colon := st.auth + strings.Index(t[st.auth:limit], ":/")
		r.give(st.auth, colon, Host)
		at = colon + 1
	}
	i := r.until(at, limit, pathEnd, inQuery)
	r.segments(at, i)
	for i < limit && t[i] == ';' {
		j := r.until(i+1, limit, urlEnd, inQuery)
		r.values(i+1, j, false, false)
		i = r.until(j, limit, pathEnd, inQuery)
		r.segments(j, i)
	}
	open := false
	if i < limit && (t[i] == '?' || t[i] == '&') {
		j := r.until(i+1, limit, "#"+stops, false)
		first := t[i] == '?'
		r.values(i+1, j, first, first && st.form == path || !first && relative)
		open, i = j == limit, j
	}
	if i < limit && t[i] == '#' {
		j := r.until(i+1, limit, stops, false)
		r.values(i+1, j, false, false)
		open = j == limit
	}
	return open
}

func (r *reader) segments(from, to int) {
	for at := from; at < to; {
		next := r.until(at, to, "/", false)
		end := next
		if end == r.end {
			end = at + len(strings.TrimRight(r.t[at:end], hostEnd+".:"))
		}
		r.give(at, end, Segment)
		at = next + 1
	}
}

// values gives the values of the pairs in [from, to), which & and ; part. keyless says that a text with no equals sign is one.
func (r *reader) values(from, to int, keyless, relative bool) {
	if from >= to {
		return
	}
	if keyless && strings.IndexByte(r.t[from:to], '=') < 0 {
		r.emit(Part{Start: from, End: to, Kind: Value, Relative: relative})
		return
	}
	for at := from; at < to; {
		next := r.until(at, to, "&;", false)
		if eq := strings.IndexByte(r.t[at:next], '='); eq >= 0 && at+eq+1 < next {
			r.emit(Part{Start: at + eq + 1, End: next, Kind: Value, Name: r.t[at : at+eq], Relative: relative})
		}
		at = next + 1
	}
}

// until is where the first byte of ends stands in [i, limit), or an & if amp, or limit.
func (r *reader) until(i, limit int, ends string, amp bool) int {
	from := i
	for i < limit && (words[r.t[i]] || !is(ends, r.t[i]) && (!amp || r.t[i] != '&')) {
		i++
	}
	r.work += i - from
	return i
}

func (r *reader) give(from, to int, k Kind) {
	if from < to {
		r.emit(Part{Start: from, End: to, Kind: k})
	}
}

func (r *reader) emit(p Part) {
	if !r.done && !r.yield(p) {
		r.done = true
	}
}

const maxAnnotation = 40

// annotation is an @ before which no login stands: of a name in Redfish, of a container image, or of a file with a version or
// a size in its name.
var annotation = regexp.MustCompile(`^@(?:odata\.|Redfish\.|Message\.|sha[0-9]+:|` +
	`v?[0-9][\w.\-]{0,24}\.(?:m?js|css|map|png|jpe?g|gif|svg|ico|webp|woff2?)(?:[^\w.:\-]|$))`)

// coded finds what may be the logins of the URLs in t whose signs are escaped, each with the host behind it, and gives them
// among the parts that it is called with.
type coded struct {
	t       string
	yield   func(Part) bool
	noLogin func(string) bool // or nil
	from    int               // where the next one is looked for
	// The one that was found: its login from start to at, the @ or where it was cut off, and its host.
	start, at, host, end int
}

// sign reads the sign at i that parts a URL, escaped or not, and gives its length. It is 0 for any other. Backslashes in a row
// are one sign.
func sign(t string, i int) (byte, int) {
	n, code := i+1, ""
	switch t[i] {
	case ':', '/', '@', '?', '#':
		return t[i], 1
	case '%':
		for strings.HasPrefix(t[n:], "25") {
			n += 2
		}
		code, n = t[n:min(len(t), n+2)], n+2
	case '&':
		for strings.HasPrefix(t[n:], "amp;") {
			n += 4
		}
		name, _, ok := strings.Cut(t[n:min(len(t), n+8)], ";")
		if !ok {
			return 0, 1
		}
		if code = entities[strings.ToLower(name)]; code == "" {
			return 0, 1
		}
		n += len(name) + 1
	case '\\':
		for n < len(t) && t[n] == '\\' {
			n++
		}
		rest := t[n:]
		switch {
		case strings.HasPrefix(rest, "/"):
			return '/', n + 1 - i
		case strings.HasPrefix(rest, "u00"):
			code, n = rest[3:min(len(rest), 5)], n+5
		case strings.HasPrefix(rest, "x"):
			code, n = rest[1:min(len(rest), 3)], n+3
		default:
			return '\\', n - i
		}
	}
	if c, err := strconv.ParseUint(code, 16, 8); len(code) == 2 && err == nil && is(`:/\@?#`, byte(c)) {
		return byte(c), n - i
	}
	return 0, 1
}

// entities are the names and numbers that HTML has for the signs, each with its code.
var entities = map[string]string{
	"colon": "3a", "#58": "3a", "#x3a": "3a", "sol": "2f", "#47": "2f", "#x2f": "2f", "bsol": "5c", "#92": "5c", "#x5c": "5c",
	"commat": "40", "#64": "40", "#x40": "40", "quest": "3f", "#63": "3f", "#x3f": "3f", "num": "23", "#35": "23", "#x23": "23",
}

var (
	colons = table(`:%&\`)                              // what a colon may start with
	signs  = table(`:/\@?#%&` + blanks + quotes + "<>") // the same of any sign, and what ends a URL for certain
	words  = table(alphanumeric)                        // what ends nothing
)

func table(set string) (t [256]bool) {
	for i := range len(set) {
		t[set[i]] = true
	}
	return t
}

// opens is where the authority starts of the URL whose scheme ends at the sign at i, or 0. hidden says that the reader does
// not see that URL.
func opens(t string, i int) (auth int, hidden bool) {
	if i == 0 || t[i] == ':' && (i+1 == len(t) || t[i+1] != '/' && !colons[t[i+1]]) || !is(alphanumeric, t[i-1]) {
		return 0, false
	}
	c, n := sign(t, i)
	if c != ':' {
		return 0, false
	}
	hidden, auth = n > 1, i+n
	for range 2 {
		if auth >= len(t) {
			return 0, false
		}
		if c, n = sign(t, auth); c != '/' && c != '\\' {
			return 0, false
		}
		hidden = hidden || t[auth] == '%'
		if auth += n; c == '\\' && t[auth-1] == '\\' && n > 1 {
			break
		}
	}
	return auth, hidden
}

// next finds the next one.
func (c *coded) next() bool {
	t := c.t
	for i := c.from; i < len(t); i++ {
		if !colons[t[i]] {
			continue
		}
		if auth, hidden := opens(t, i); auth > 0 {
			if c.from = auth; c.read(auth, hidden) {
				return true
			}
			i = auth - 1
		}
	}
	c.from, c.start = len(t), len(t)+1
	return false
}

// read looks for a login at start, up to what ends the URL for certain. If the URL is not hidden, the reader finds each login
// in it that has a sign as it is.
func (c *coded) read(start int, hidden bool) bool {
	t := c.t
	at, slash, account := -1, -1, false // the last @, the first slash, and whether a colon is before that @
	host, colon, port, tail := start, -1, -1, -1
	end := start
	for end < len(t) {
		if !signs[t[end]] {
			end++
			continue
		}
		if is(blanks+quotes+"<>", t[end]) {
			break
		}
		if auth, _ := opens(t, end); auth > 0 {
			end = start + len(strings.TrimRight(t[start:end], schemeSet))
			break
		}
		s, n := sign(t, end)
		if !hidden && n == 1 && is("/?#", s) {
			break
		}
		switch {
		case !hidden && n == 1 && (s == ':' || s == '@'):
			return false
		case s == '@':
			at, host, account, colon, tail = end, end+n, account || colon >= 0, -1, -1
		case s == ':' && colon < 0:
			colon, port = end, end+n
		case s == '/' && slash < 0:
			slash = end
		}
		if tail < 0 && (s != 0 && is("/?#", s) || t[end] == '&' && s == 0) {
			tail = end
		}
		end += n
	}
	end = start + len(strings.TrimRight(t[start:end], `\`))
	if tail < 0 {
		tail = end
	}
	cut := false
	if colon > host && colon < tail {
		s := siteOf(t[host:colon] + ":" + t[port:max(port, tail)])
		cut = s.odd && !s.empty && strings.Trim(s.name, digits+".") != ""
	}
	switch {
	case cut: // what is no port is of a password
		at, host = end, end
	case at <= start || !account && slash >= 0 && slash < at || !strings.ContainsAny(t[start:at], alphanumeric):
		return false
	}
	if c.noLogin != nil && c.noLogin(t[start:at]) {
		return false
	}
	c.start, c.at, c.host, c.end = start, at, host, host
	for c.end < end && is(hostSet, t[c.end]) {
		c.end++
	}
	return true
}

// before gives what was found before the place at, and finds what follows.
func (c *coded) before(at int) bool {
	for c.start < at {
		if to := min(c.at, at); c.start < to && !c.yield(Part{Start: c.start, End: to, Kind: Unclear}) ||
			c.host < c.end && c.end <= at && !c.yield(Part{Start: c.host, End: c.end, Kind: Host}) {
			return false
		}
		if c.end > at {
			c.start = at
			break
		}
		c.next()
	}
	return true
}

// part gives p, and before it what is found. The segments and hosts that a login is in are not given.
func (c *coded) part(p Part) bool {
	if (p.Kind == Segment || p.Kind == Host) && p.Start < c.end && p.End > c.start {
		return true
	}
	if !c.before(p.Start) || !c.yield(p) {
		return false
	}
	for c.start < p.End {
		if c.start = max(c.start, p.End); c.start < c.at {
			break
		}
		c.next()
	}
	return true
}
