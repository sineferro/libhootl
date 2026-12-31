// SPDX-License-Identifier: BSD-3-Clause

package texturl

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// The rule. A login ends at the last @ before the path of its URL. If there is none, but a colon that no port follows, no host
// stands there: a sign in the password looked like the end, and the login goes on to the last @ of the URL. That may take in
// more than the login, and never less.
//
// Else a host seems to stand there, and what follows it says whether an @ behind it may end a login all the same. If so, all from
// the start of the login to that @ is unclear:
//
//	name:port   and / ? # < > " ' \  of a name with no dot, and of one with a dot if it is no / or ?
//	name/name:                        DOMAIN/user:password
//	name\name                         DOMAIN\user, where name has a dot or is an address
//	user:password@host:port/          the @ may be of the password, and so may one that a quote or a blank parts from the host
//	name:text   and no @ in the URL   the @ is behind a quote or a blank, or the text was cut off before it

// maxAway is how many bytes past the end of a word, or past a quote that may end a URL, the @ of a login is looked for.
const maxAway = 128

const (
	digits  = "0123456789"
	maxPort = 65535
	quotes  = "\"'"
	// portEnd are the signs that may stand behind a port in a text.
	portEnd = hostEnd + ".!:}`"
)

var (
	// filled is what stands in the place of a part of a login: a redaction, or a word of a help text.
	filled = regexp.MustCompile(`(?i)^<(?:redacted:[0-9]{1,19}|[a-z_.\-]{0,32}` +
		`(?:user|pass|pwd|name|login|account|secret|domain|host|addr|server)[a-z_.\-]{0,32})>`)
	// variable is a name that a program or a shell puts a value for.
	variable = `(?:\$?\{[^{}\s"'/@]{1,64}\}|%[sdu]|\$[A-Z_]{1,32})`
	holder   = regexp.MustCompile(`^` + variable)
	// portWord is what a text has in the place of a port.
	portWord = regexp.MustCompile(`^(?:(?i:ports?\b)|(?:` + variable + `|-1|(?i:null|undefined|none|nil|nan))` +
		"[),;\\].!:}`]*$)")
	// servers are more than one host, each with its port, as a client of a cluster takes them.
	servers = regexp.MustCompile(`^[\w.\-]+:[0-9]{1,5}(?:[,;][\w.\-]+:[0-9]{1,5})+[,;]?$`)
	// namedNext is the segment of a path that a colon ends, as the account does in DOMAIN/user:password.
	namedNext  = regexp.MustCompile(`^[^/?#<>\\"'@,;|()\[\]{}&=:]{1,128}:`)
	macNext    = regexp.MustCompile(`^(?:[0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}@`)
	charCode   = regexp.MustCompile(`^u[0-9A-Fa-f]{4}`)
	anotherURL = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://`)
	htmlTag    = regexp.MustCompile(`^<[a-zA-Z][a-zA-Z0-9]*[\s/>]`)
)

const maxFilled = 96

// filledAt is the length of what is filled in at the start of t, or 0.
func filledAt(t string) int {
	if t == "" || t[0] != '<' {
		return 0
	}
	return len(filled.FindString(t[:min(len(t), maxFilled)]))
}

// isFilled says whether t holds nothing else.
func isFilled(t string) bool {
	for t != "" {
		n := filledAt(t)
		if n == 0 {
			return false
		}
		t = t[n:]
	}
	return true
}

// colonIn is where the first colon of t stands that is not of what is filled in, or -1.
func colonIn(t string) int {
	for i := 0; i < len(t); i++ {
		switch t[i] {
		case ':':
			return i
		case '<':
			i += max(0, filledAt(t[i:])-1)
		}
	}
	return -1
}

// login is what the login of a URL leaves to be read.
type login struct {
	host  int  // where the host starts, or -1 if there is none to read
	end   int  // up to where the text is read
	query bool // an & ends the host
}

// site is what an authority is, as far as its signs tell.
type site struct {
	name  string
	port  bool // a port follows the name
	odd   bool // a colon follows it, and no port
	empty bool // nothing follows that colon
	fixed bool // the name is an address, or a variable, and no account
	short bool // it is neither, and has no dot
	bare  bool // all may be an address of IPv6 without its brackets
}

func siteOf(a string) site {
	if strings.HasPrefix(a, "[") {
		return site{name: a, fixed: true}
	}
	v := 0
	if a != "" && is("{$%", a[0]) {
		v = len(holder.FindString(a[:min(len(a), maxFilled)]))
	}
	c := colonIn(a[v:])
	if c < 0 {
		c = len(a) - v
	}
	c += v
	s := site{name: a[:c]}
	s.fixed = v > 0 && v == c || strings.Count(s.name, ".") == 3 && strings.Trim(s.name, digits+".") == ""
	s.short = !s.fixed && strings.IndexByte(strings.TrimRight(s.name, "."), '.') < 0
	if c == len(a) {
		return s
	}
	_, err := netip.ParseAddr(strings.TrimRight(a, ".,;:)"))
	s.bare = err == nil && len(strings.FieldsFunc(a, func(c rune) bool { return c == ':' })) > 2
	port := a[c+1:]
	n := len(port) - len(strings.TrimLeft(port, digits))
	behind := strings.TrimLeft(port[n:], portEnd)
	number, _ := strconv.Atoi(port[:min(n, 5)])
	s.port = n >= 1 && n <= 5 && number <= maxPort && behind == "" || isPortWord(port) ||
		n >= 1 && strings.IndexByte(behind, ':') >= 0 && servers.MatchString(a)
	s.odd = !s.port && (port == "" || !isFilled(port))
	s.empty = n == 0 && behind == ""
	return s
}

func isPortWord(t string) bool { return t != "" && is("pPnNuU-{$%", t[0]) && portWord.MatchString(t) }

// login gives the user and the password of the URL st, or all that may be of them as unclear.
func (r *reader) login(st start, inQuery bool) login {
	t, auth := r.t, st.auth
	none := login{host: auth, end: auth, query: inQuery}
	switch st.form {
	case path, export:
		return none
	case escaped, noScheme:
		none.host = -1
	}
	bound := r.bound(st)
	at, plain := st.at, false
	if st.form != noScheme {
		at, plain = r.first(st, bound, inQuery)
	}
	if at == 0 {
		return none
	}
	first, sure := at, plain
	secret, redacted := !plain, isFilled(t[auth:at])
	if c := colonIn(t[auth:at]); plain && c >= 0 {
		secret, redacted = true, isFilled(t[auth:auth+c]) && isFilled(t[auth+c+1:at])
	}
	for at < r.end && t[at] == '@' {
		next := r.second(start{auth: at + 1, scheme: st.form != noScheme}, max(bound, at+1), inQuery, secret, redacted)
		if next == 0 {
			break
		}
		at, plain, secret, redacted = next, false, true, false
		bound = r.bound(start{from: min(at+1, r.end), auth: min(at+1, r.end)})
	}
	if !plain && r.noLogin != nil && r.noLogin(t[auth:at]) {
		switch {
		case sure:
			at, plain = first, true
		case st.form == noScheme && t[at:min(at+1, r.end)] == "@":
			return login{host: at + 1, end: at + 1}
		default:
			return none
		}
	}
	switch c := colonIn(t[auth:at]); {
	case !plain:
		r.unlessFilled(auth, at, Unclear)
	case c >= 0:
		r.unlessFilled(auth, auth+c, User)
		r.unlessFilled(auth+c+1, at, Password)
	default:
		r.unlessFilled(auth, at, User)
	}
	if at == len(t) || t[at] != '@' {
		return login{host: -1, end: at}
	}
	return login{host: at + 1, end: at + 1, query: inQuery}
}

func (r *reader) unlessFilled(from, to int, k Kind) {
	if !isFilled(r.t[from:to]) {
		r.give(from, to, k)
	}
}

// first is where the login of st ends, at an @ or where the text was cut off, and whether that is plain. It is 0 if there is
// none.
func (r *reader) first(st start, bound int, inQuery bool) (int, bool) {
	t, auth := r.t, st.auth
	end := r.delimiter(auth, bound, inQuery)
	s := siteOf(t[auth:end])
	switch {
	case end < bound && t[end] == '@':
		return r.toHost(r.lastIn(auth, r.authority(auth, bound, inQuery)), bound, inQuery), true
	case s.odd:
		if at := r.last(auth, bound); at >= 0 {
			return at, true
		}
		return r.beyondOrCut(st, s, end, bound), false
	case s.port:
		return r.behindPort(s, end, bound), false
	case end == bound:
		from, to := r.nextLine(bound)
		if c := colonIn(t[from:to]); c == 0 || c > 0 && s.name == "" {
			return r.find(from, to), false
		}
		return 0, false
	}
	next := end
	for next < bound && t[next] == '\\' {
		next++
	}
	switch {
	case next < bound && t[next] == '/' && s.name != "":
		rest := t[next+1 : bound]
		if s.fixed || !namedNext.MatchString(rest[:min(len(rest), maxAway+1)]) || macNext.MatchString(rest) {
			break
		}
		if !s.short {
			return max(r.doubted(end, bound), 0), false
		}
		at := r.last(end, bound)
		if at >= 0 && isAnnotation(t[at:]) {
			at = r.doubted(end, bound)
		} else if at < 0 {
			at = r.further(st, bound)
		}
		return max(at, 0), false
	case is("\\\"'", t[end]):
		// The sign is of an account, as in DOMAIN\user, or of a password.
		code := r.lineEnd(end, next, bound, !s.short)
		if s.fixed || code || !s.short && next < bound && is(quotes, t[next]) {
			return max(r.doubted(end, bound), 0), false
		}
		stop := r.authority(auth, bound, inQuery)
		if at := r.lastIn(auth, stop); at >= 0 {
			return r.toHost(at, bound, inQuery), true
		}
		if colonIn(t[auth:stop]) < 0 {
			break
		}
		if at := r.last(auth, bound); at >= 0 {
			return at, true
		}
		return r.beyondOrCut(st, site{name: s.name}, stop, bound), false
	}
	return 0, false
}

// lineEnd says whether the backslashes in [at, next) start a sign that a program wrote by its code, such as \n if ends.
func (r *reader) lineEnd(at, next, bound int, ends bool) bool {
	return (next-at)%2 == 1 && (ends && is("nrt", r.t[min(next, len(r.t)-1)]) || charCode.MatchString(r.t[next:bound]))
}

// toHost is at, or the last @ before bound if no host stands behind at.
func (r *reader) toHost(at, bound int, inQuery bool) int {
	end := r.delimiter(at+1, bound, inQuery)
	if s := siteOf(r.t[at+1 : end]); end == at+1 || s.odd {
		return max(at, r.last(at+1, bound))
	}
	return at
}

// behindPort is the @ that may end a login whose password begins like the port of s, which ends at end, or 0.
func (r *reader) behindPort(s site, end, bound int) int {
	t := r.t
	if s.fixed || strings.HasPrefix(t[end:bound], "/redfish/v1/") { // no password goes on like that
		return 0
	}
	if s.short {
		if at := r.behindQuote(bound); at > 0 {
			return at
		}
		return max(r.inQuery(end, bound), 0)
	}
	if end < bound && is(portEnd, t[end-1]) && is("/?", t[end]) { // no port has a sign before its path
		return max(r.doubted(end, bound), 0)
	}
	if end == bound || !is("#"+stops, t[end]) || htmlTag.MatchString(t[end:bound]) ||
		t[end] == '\\' && r.lineEnd(end, end+1, bound, true) {
		return 0
	}
	return max(r.inQuery(end, bound), 0)
}

// inQuery is doubted from a port on. A query or a fragment right behind that is more likely of a password, whatever names are in
// it.
func (r *reader) inQuery(from, to int) int {
	if from < to && is("?#", r.t[from]) {
		return r.last(from, to)
	}
	return r.doubted(from, to)
}

// second is where a login that seems to end before the host of st may do so all the same, or 0. secret says that it has a
// password, and redacted that nothing else is left of it than redactions.
func (r *reader) second(st start, bound int, inQuery, secret, redacted bool) int {
	t, host := r.t, st.auth
	end := r.delimiter(host, bound, inQuery)
	s := siteOf(t[host:end])
	if secret || s.port && !s.fixed {
		at := r.doubted(end, bound)
		if !secret || end < bound && t[end] == '#' {
			at = r.inQuery(end, bound)
		}
		if at >= 0 {
			return at
		}
	}
	switch {
	case host == end && bound == r.end && !redacted:
		return r.find(bound, r.until(bound, min(len(t), bound+maxAway), "\r\n", false))
	case host == end:
		// JSON goes on with more quotes than a password may be taken to have.
		at := -1
		if bound < r.end && !redacted && is("\\\"'", t[bound]) {
			at = r.last(bound, r.end)
		}
		if at < 0 || at+1 == r.end || !is(hostSet+"[", t[at+1]) ||
			strings.Count(t[bound:at], `"`)+strings.Count(t[bound:at], "'") > 3 {
			return 0
		}
		return at
	case s.bare:
	case s.odd && (s.short || !s.empty):
		return r.beyondOrCut(st, s, end, bound)
	case s.odd:
		return r.behindQuote(bound)
	case !secret && (!s.short || !s.port) || end < bound:
	case bound < r.end:
		return r.behindQuote(bound)
	case s.short && !s.port && !isFilled(s.name):
		if from, to := r.nextLine(bound); from < to {
			return r.find(from, to)
		}
		next := bound
		for next < len(t) && (t[next] == ' ' || t[next] == '\t') {
			next++
		}
		if !strings.HasPrefix(t[next:], "//") {
			return r.find(next, r.until(next, min(len(t), bound+maxAway), blanks, false))
		}
	}
	return 0
}

// beyondOrCut is where what may be a login ends, if the host s of st has a colon and no port and no @ follows before bound: 0 for
// none.
func (r *reader) beyondOrCut(st start, s site, end, bound int) int {
	if s.bare || end > st.auth+len(s.name) && isPortWord(r.t[st.auth+len(s.name)+1:end]) {
		return 0
	}
	from, to := r.nextLine(bound)
	if s.empty && !s.short && (end == bound || r.t[end] == '/') && from == to { // no sign of a password follows the colon
		return r.behindQuote(bound)
	}
	if at := r.further(st, bound); at > 0 {
		return at
	}
	if !st.scheme || strings.Trim(s.name, digits+".") == "" {
		return 0
	}
	if at := r.find(from, to); at > 0 {
		return at
	}
	if s.empty {
		return 0
	}
	return max(bound, to) // the rest of the password may be the next line's first word
}

// nextLine is the first word of the line after the one that ends at at, where a login that was broken over two lines goes on. It
// is empty if no line ends there, or an empty one follows.
func (r *reader) nextLine(at int) (from, to int) {
	if at != r.end {
		return 0, 0
	}
	rest := strings.TrimLeft(r.t[at:min(len(r.t), at+maxAway)], " \t")
	line := strings.TrimPrefix(strings.TrimPrefix(rest, "\r"), "\n")
	word := strings.TrimLeft(line, " \t")
	if len(line) == len(rest) || word == "" || is("\r\n", word[0]) {
		return 0, 0
	}
	from = min(len(r.t), at+maxAway) - len(word)
	return from, r.until(from, len(r.t), blanks, false)
}

// further is the @ behind the bound of the URL st that may end its login, or 0.
func (r *reader) further(st start, bound int) int {
	at := 0
	switch {
	case bound == r.end || bound != r.scheme(st.auth):
		at = r.find(bound, r.until(bound, min(len(r.t), bound+maxAway), "\r\n", false))
	case !is(tokenStart, r.t[bound-1]):
		at = max(0, r.last(bound, r.end)) // what seems to be the next URL has the rest of the login
	}
	if at > 0 && !st.scheme {
		// A share has a path.
		if end := r.until(at+1, len(r.t), blanks+"/", false); end == len(r.t) || r.t[end] != '/' {
			return 0
		}
	}
	return at
}

// behindQuote is where the @ stands that follows a quote at at with no other quote before it, or 0.
func (r *reader) behindQuote(at int) int {
	for at < r.end && r.t[at] == '\\' {
		at++
	}
	if at == r.end || !is(quotes, r.t[at]) {
		return 0
	}
	return r.find(at, r.until(at+1, min(r.end, at+maxAway), "\"'<>", false))
}

// find is where the last @ before a host stands in [from, to), no further than maxAway and before another URL, or 0.
func (r *reader) find(from, to int) int {
	t := r.t
	to = min(to, from+maxAway)
	if to <= from {
		return 0
	}
	if m := anotherURL.FindStringIndex(t[from:to]); m != nil {
		to = from + m[0]
	}
	r.work += to - from
	for i := from; i < to; i++ {
		if t[i] == '@' && i+1 < len(t) && (t[i+1] == '[' || is(hostSet, t[i+1])) && !isAnnotation(t[i:]) {
			word := r.until(i, to, blanks, false)
			return i + strings.LastIndexByte(t[i:word], '@')
		}
	}
	return 0
}

// named says whether a name, a colon and an @ follow at at with no slash in between. If cut, the text may also end before the @,
// where no port follows the colon.
func (r *reader) named(at int, cut bool) bool {
	colon := r.until(at, min(r.end, at+maxAway), "/?#@:\"'<>", false)
	if colon == at || colon == r.end || r.t[colon] != ':' {
		return false
	}
	end := r.until(colon, min(r.end, colon+maxAway), "/@", false)
	if end < r.end && r.t[end] == '@' {
		return true
	}
	s := siteOf(r.t[at:r.until(colon, end, stops, false)])
	return cut && end == r.end && s.odd && !s.empty
}

var (
	// shortLogin is an account and the colon before its password, where no scheme is.
	shortLogin = regexp.MustCompile(`^[\w.+\-]+(?:(?:\\{1,4}|@|%5[cC]|%40)[\w.\-]+)?:`)
	// numbers are a time, a ratio, or the address of a device.
	numbers = regexp.MustCompile(`^[0-9]+:[0-9A-Fa-f.:]+$`)
	// addressed are the words before the colon of a mail address and the like.
	addressed = regexp.MustCompile(`(?i)^(?:mailto|xmpp|acct|sips?):`)
	// labelled are those that more often stand before an address or a name than are an account.
	labelled = regexp.MustCompile(`(?i)^(?:user|account|login|e?-?mail|from|to|cc|bcc|by|contact|author|maintainer|reply-to|` +
		`owner|id|name|host|addr|address|principal|npm|image|tag):`)
	// version is what stands behind the @ of a package, or of a node of a device tree.
	version = regexp.MustCompile(`^(?:[0-9]+\.[\w.\-]*|[0-9][0-9A-Fa-f]*)$`)
	number  = regexp.MustCompile(`^[0-9]+\.[0-9.]+$`)
)

// withoutScheme is the @ that ends the login of the word at k, as in user:password@host/path, or 0. A login that has nothing
// behind its host looks like much else. As the host may be the rest of a password with an @, such a login ends with its word.
func (r *reader) withoutScheme(k int) int {
	t := r.t
	if r.last(k, r.end) < 0 || k > 0 && filledAt(t[k-1:r.end]) > 0 {
		return 0
	}
	m := shortLogin.FindStringIndex(t[k:min(r.end, k+maxAway)])
	if m == nil {
		return 0
	}
	colon := k + m[1]
	if auth, _ := opens(t[:r.end], colon-1); auth > 0 {
		return 0
	}
	bound, at := r.bound(start{from: k, auth: k}), 0
	for i := colon; i < min(bound, colon+maxAway) && t[i] != '/'; i++ {
		if r.work++; t[i] == '@' {
			at = i
		}
	}
	if at <= colon || isAnnotation(t[at:]) || numbers.MatchString(t[k:at]) || macNext.MatchString(t[k:at+1]) {
		return 0
	}
	if _, err := netip.ParseAddr(t[k:at]); err == nil {
		return 0
	}
	rest := t[at+1 : min(bound, at+maxAway)]
	if strings.HasPrefix(rest, "[") {
		if i := strings.IndexByte(rest, ']'); i > 0 && strings.Trim(rest[1:i], hostSet+":%") == "" {
			return at
		}
		return 0
	}
	behind := strings.TrimLeft(rest, hostSet)
	host := strings.TrimRight(rest[:len(rest)-len(behind)], ".")
	_, err := netip.ParseAddr(host)
	switch {
	case host == "" || err != nil && number.MatchString(host):
		return 0
	case len(behind) > 1 && behind[0] == ':' && !is(hostEnd+stops, behind[1]):
		return at
	case addressed.MatchString(t[k:at]):
		return 0
	case behind != "" && behind[0] == '/':
		return at
	case t[colon] == ':' || labelled.MatchString(t[k:at]) || err != nil && version.MatchString(host):
		return 0
	}
	if err == nil {
		return at
	}
	return at + len(strings.TrimRight(t[at:bound], portEnd))
}

// delimiter is where the authority at at ends for the first time: at a sign that ends one or at an @.
func (r *reader) delimiter(at, bound int, inQuery bool) int {
	return r.beyond(at, bound, urlEnd+"@", inQuery)
}

// authority is where the authority at at ends if quotes and backslashes are of its login.
func (r *reader) authority(at, bound int, inQuery bool) int {
	return r.beyond(at, bound, "/?#<>", inQuery)
}

func (r *reader) beyond(at, bound int, ends string, inQuery bool) int {
	for {
		at = r.until(at, bound, ends, inQuery)
		n := filledAt(r.t[at:bound])
		if n == 0 {
			return at
		}
		at += n
	}
}

// ahead is what was found last behind the place that is read, so that a word of many URLs is not read to its end for each.
type ahead struct {
	colon, scheme int // the next ://, and where the scheme before it starts
	asked, quote  int // from where a quote was looked for, and where the signs that escape it start
	mark          int // where that quote stands
	tag, tagFrom  int // the next </, and from where it was looked for
	inBound       lastAt
	inWord        lastAt
	inDoubt       lastAt
	set           bool
}

// lastAt is the last @ before a bound, or -1 if there is none from from on.
type lastAt struct{ from, bound, at int }

// bound is where the URL st ends if its login may hold any sign: at a quote that ends it, at a tag, or at the next URL.
func (r *reader) bound(st start) int {
	if !r.ahead.set {
		r.ahead = ahead{colon: -1, asked: r.end, tagFrom: r.end, inBound: lastAt{bound: -1},
			inWord: lastAt{bound: -1}, inDoubt: lastAt{bound: -1}, set: true}
	}
	to := min(r.scheme(st.auth), r.quote(st.auth), r.tag(st.auth))
	if st.from > 0 && r.t[st.from-1] == '<' {
		if i := r.beyond(st.auth, to, "<>\"", false); i < to && r.t[i] == '>' {
			return i
		}
	}
	return max(st.auth, to)
}

// scheme is where the next URL after at starts that has a scheme. One right behind a colon is none, but of a password.
func (r *reader) scheme(at int) int {
	a, t := &r.ahead, r.t
	if a.colon < at {
		for from := at; ; from = a.colon + 3 {
			i := strings.Index(t[from:r.end], "://")
			if i < 0 {
				r.work += r.end - from
				a.colon, a.scheme = r.end, r.end
				break
			}
			a.colon = from + i
			for a.scheme = a.colon; a.scheme > at && is(schemeSet, t[a.scheme-1]); {
				a.scheme--
			}
			r.work += i + 3 + a.colon - a.scheme
			if strings.ContainsFunc(t[a.scheme:a.colon], unicode.IsLetter) && (a.scheme == at || t[a.scheme-1] != ':') {
				break
			}
		}
	}
	return max(at, a.scheme)
}

// quote is where the next quote stands that may end a URL, with the signs that escape it. After any but these signs it may as
// well be of a password.
func (r *reader) quote(at int) int {
	a, t := &r.ahead, r.t
	if at < a.asked || a.mark < at {
		a.asked, a.quote, a.mark = at, r.end, r.end
		for i := at; i < r.end; i++ {
			if i = r.until(i, r.end, quotes, false); i == r.end {
				break
			}
			if i+1 == r.end || is(",:;}])><|&+\\\"'", t[i+1]) {
				a.mark = i
				for a.quote = i; a.quote > at && t[a.quote-1] == '\\'; a.quote-- {
				}
				break
			}
		}
	}
	return max(at, a.quote)
}

func (r *reader) tag(at int) int {
	a := &r.ahead
	if at < a.tagFrom || a.tag < at {
		a.tagFrom, a.tag = at, r.end
		if i := strings.Index(r.t[at:r.end], "</"); i >= 0 {
			a.tag = at + i
		}
		r.work += a.tag - at
	}
	return a.tag
}

// last is where the last @ in [from, to) stands, or -1. to is a bound, which many URLs may share.
func (r *reader) last(from, to int) int {
	l := &r.ahead.inBound
	if to == r.end {
		l = &r.ahead.inWord
	}
	return l.find(from, to, r.lastIn)
}

// doubted is last for an @ that is not of an annotation, nor in the value of a name in a query, where a mail address stands.
func (r *reader) doubted(from, to int) int {
	return r.ahead.inDoubt.find(from, to, func(from, to int) int {
		at, named := -1, false
		r.work += max(0, to-from)
		for i := to - 1; i >= from; i-- {
			switch r.t[i] {
			case '@':
				if at < 0 && !isAnnotation(r.t[i:]) {
					at = i
				}
			case '=':
				named = at >= 0
			case '?', '&', ';', '#':
				if at >= 0 && !named {
					return at
				}
				at, named = -1, false
			}
		}
		return at
	})
}

func (l *lastAt) find(from, to int, in func(from, to int) int) int {
	if to != l.bound || l.at < 0 && from < l.from {
		*l = lastAt{from, to, in(from, to)}
	}
	if l.at < from {
		return -1
	}
	return l.at
}

func (r *reader) lastIn(from, to int) int {
	if from >= to {
		return -1
	}
	r.work += to - from
	if i := strings.LastIndexByte(r.t[from:to], '@'); i >= 0 {
		return from + i
	}
	return -1
}

func isAnnotation(t string) bool { return annotation.MatchString(t[:min(len(t), maxAnnotation)]) }
