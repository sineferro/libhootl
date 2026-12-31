// SPDX-License-Identifier: BSD-3-Clause

// Package textpair finds a value in a text by the name beside it, as password=x in a log, --token x in a command or
// <Secret>x</Secret>. Use it to find a secret that the program does not know, where redact/credential is for those that it does.
//
// Texts are cut off, escaped once or twice, or end a value with nothing but the next pair. Where nothing says where a value ends,
// the pair is Loose, and Candidates has what the value may be.
package textpair

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sineferro/libhootl/redact/credential"
	"github.com/sineferro/libhootl/redact/textset"
)

// Pair is a value that stands in a text beside a name: an assignment, a command's option or an element of XML.
type Pair struct {
	Name, Value string
	First       string // the value's first word, which tells what kind of value it is
	Start, End  int    // where the value stands in the text
	Colon       bool   // it is an assignment by a colon, which prose has as well
	Last        bool   // nothing of its clause follows its first word
	Loose       bool   // nothing says where it ends, so it may hold more than the value
}

var (
	// pairHead is a name and what stands before its value: an element of XML with its value, whose end may be cut off, the name
	// and the value among an element's attributes, an option, an assignment, or a bracket right after a name.
	pairHead = regexp.MustCompile(`(?i)<(?:[\w.\-]+:)?([\w.\-]+)((?:\s[^<>]*)?)>(?:<!\[CDATA\[)?` +
		`(?:([^<]+?)(?:\]\]>)?</|([^<\s]+)[ \t]*(?:\r?\n|\z))` +
		`|\bname=\\*["']([^"'<>\\\r\n]+)\\*["'][ \t]+value=` +
		`|(?:^|[^\w\-])--?([a-z][\w\-]*)[ \t]+` +
		`|([a-z][\w.\-]*)(` + pairWord + `{0,3})\\*["'\]]?[ \t]*([=:]{1,3}>?)[ \t]*(?:(?:basic|bearer|digest|token)[ \t]+)?` +
		`|([a-z][\w.\-]*)[(\[]`)
	// attrName is the name that an element gives in an attribute.
	attrName = regexp.MustCompile(`(?i)\sname=\\*["']([^"'\\]+)`)
	// nextPair is the start of another pair after a value.
	nextPair = regexp.MustCompile(`(?i)[ \t,;&|]["'{(\[]*-{0,2}\\*["']?[a-z_$][\w.\-]*\\*["']?[ \t]*(?:=[ \t]*[^=\s]|:[ \t\\"'])`)
	// commandForm is a command with a password in an option whose name does not tell of one.
	commandForm = regexp.MustCompile(`(?i)\bipmitool\b[^\r\n]*?[ \t]((?-i:-P))[ \t]*|\b(sshpass)[ \t]+(?-i:-p)[ \t]*` +
		`|\bcurl\b[^\r\n]*?[ \t](-u|--user|--proxy-user)[ \t=]*["']?[^\s:"']+:` +
		`|\b(?:smbclient|rpcclient)\b[^\r\n]*?[ \t]((?-i:-U)|--user)[ \t=]*["']?[^\s%"']+%`)

	// passWords are the parts of names that a person's choice of word stands under.
	passWords = regexp.MustCompile(`(?i)pass|pwd?|secret|community|psk|credential`)
)

// pairWord is a word that may stand between a password's name and the sign after it.
const pairWord = `(?:[ \t]+(?:string|name|value|is|\([^()\r\n]{1,24}\)|(?:for|of)(?:[ \t]+(?:the|user|account))?[ \t]+[\w.@\-]+))`

// maxReading is the longest value that is a candidate with all that follows it on its line.
const maxReading = 256

// blanks part words, also over the end of a line.
const blanks = " \t\r\n"

// Chosen says whether a person may have chosen the value under name, as that of a password. Such a value may be any word, and may
// hold blanks and any sign.
func Chosen(name string) bool { return passWords.MatchString(name) }

// In is the pairs of t, in order, whose name cred takes and whose value take takes, but for redactions. Each name that cred takes
// must hold one of words, which are lower case and not empty: a text with none is passed over fast. The work grows with the
// length of t.
func In(t string, words []string, cred func(string) bool, take func(Pair) bool) []Pair {
	var out []Pair
	r := valueReader{t: t}
	word := -1
	for at := 0; at < len(t); {
		if at > word {
			n := indexFold(t[at:], words...)
			if n < 0 {
				break
			}
			word = at + n
			at = pairStart(t, at, word)
		}
		m := pairHead.FindStringSubmatchIndex(t[at:])
		if m == nil {
			break
		}
		for i := range m {
			if m[i] >= 0 {
				m[i] += at
			}
		}
		p, next, ok := r.pair(m, cred)
		if at = next; ok && p.Value != "" && !credential.Marked(p.Value) && take(p) {
			out = append(out, p)
			at = p.End
		}
	}
	return out
}

// pairStart is where in t, from at on, a pair may start whose name has a word at word: with the text that no blank parts
// from it, or with the element that it is an attribute of.
func pairStart(t string, at, word int) int {
	before := t[at:word]
	if i := strings.LastIndexByte(before, '<'); i > strings.LastIndexByte(before, '>') {
		return at + i
	}
	return at + strings.LastIndexAny(before, blanks) + 1
}

// pair is the pair that m, a match of pairHead, starts. next is where to look for others when it is none.
func (r *valueReader) pair(m []int, cred func(string) bool) (p Pair, next int, ok bool) {
	t, end := r.t, m[1]
	is := func(group int) bool {
		if m[2*group] < 0 {
			return false
		}
		p.Name, next = t[m[2*group]:m[2*group+1]], m[2*group+1]
		return true
	}
	switch {
	case is(1):
		if a := attrName.FindStringSubmatch(t[m[4]:m[5]]); a != nil && cred(a[1]) {
			p.Name = a[1]
		}
		if !cred(p.Name) {
			return p, next, false
		}
		i := 6
		if m[i] < 0 {
			i = 8
		}
		p.Start, p.End = m[i], m[i+1]
		p.Value = t[p.Start:p.End]
		p.First = p.Value
		return p, next, true
	case is(5):
		ok = cred(p.Name)
		p = r.value(p, end, ok && passWords.MatchString(p.Name))
	case is(6):
		if ok = cred(p.Name); ok {
			p = r.word(p, end)
		}
	case is(7):
		free := passWords.MatchString(p.Name)
		if ok = cred(p.Name) && !senseKey(t[:next]) && (free || m[16] == m[17]); !ok {
			break
		}
		p.Colon = !strings.Contains(t[m[18]:m[19]], "=")
		if m[14] > 0 && t[m[14]-1] == '-' {
			p = r.word(p, end)
		} else {
			p = r.value(p, end, free)
		}
	case is(10):
		if ok = cred(p.Name) && passWords.MatchString(p.Name); ok {
			p = r.value(p, end-1, false)
			ok = !p.Loose && mixed(p.Value) && !strings.ContainsAny(p.Value, blanks)
		}
	}
	return p, next, ok
}

var unjoined = strings.NewReplacer(" ", "", "_", "", "-", "")

// senseKey says whether t ends in the name of what a drive says went wrong.
func senseKey(t string) bool {
	t = strings.ToLower(t[max(0, len(t)-len("sense key")):])
	return strings.HasSuffix(unjoined.Replace(t), "sensekey")
}

// valueReader reads the values of one text. It keeps what it found last, so that a line with many names is not read to its end
// for each.
type valueReader struct {
	t      string
	line   lastFound
	next   lastFound
	words  lastFound
	quotes [2][4]lastFound // by the quote and the signs that escape it
	closes [4]lastFound    // by the bracket
}

// lastFound is a place found: whoever looks from between from and to finds the same.
type lastFound struct{ from, to int }

func (l *lastFound) find(at int, look func() int) int {
	if at < l.from || at > l.to || l.to == 0 {
		l.from, l.to = at, look()
	}
	return l.to
}

func (r *valueReader) lineEnd(at int) int {
	return r.line.find(at, func() int {
		if i := strings.IndexAny(r.t[at:], "\r\n"); i >= 0 {
			return at + i
		}
		return len(r.t)
	})
}

// pairEnd is where the value at at ends when only another pair or the line's end can say so.
func (r *valueReader) pairEnd(at int) int {
	return r.next.find(at, func() int {
		end := r.lineEnd(at)
		if m := nextPair.FindStringIndex(r.t[at:end]); m != nil {
			return at + m[0]
		}
		return end
	})
}

// wordEnd is the end of the word at at, a word of any signs.
func (r *valueReader) wordEnd(at int) int {
	return r.words.find(at, func() int {
		if i := strings.IndexAny(r.t[at:], blanks); i >= 0 {
			return at + i
		}
		return len(r.t)
	})
}

// tight are the signs that no token or key holds.
const tight = " \t\r\n\f\v,;&|\"'<>()[]{}\\"

// value reads the value of p at at. One in quotes or brackets ends with them. free says that any other may hold any sign: it ends
// before the next pair, or with the line.
func (r *valueReader) value(p Pair, at int, free bool) Pair {
	t := r.t
	start, end, ok := r.quoted(at)
	if ok {
		return r.closed(p, start, end)
	}
	at = start // after a quote that nothing closes
	n := credential.MarkedAt(t[at:])
	start, end, ok = at, at+n, n > 0
	if !ok {
		start, end, ok = r.bracketed(at)
	}
	if ok {
		angled := t[at] == '<'
		if free && angled && end > start { // a known part of the value may have gone already
			if stop := min(r.pairEnd(at), r.wordEnd(end)); stop > end && strings.ContainsFunc(t[end:stop], alphanumeric) {
				return r.freely(p, at)
			}
		}
		p.Loose = angled
		return r.closed(p, start, end)
	}
	if free {
		return r.freely(p, at)
	}
	end = len(t)
	if i := strings.IndexAny(t[at:], tight); i >= 0 {
		end = at + i
	}
	return r.closed(p, at, end)
}

// word reads the value of an option, which is one word or in quotes.
func (r *valueReader) word(p Pair, at int) Pair {
	start, end, ok := r.quoted(at)
	if !ok {
		start, end = at, at+len(strings.TrimRight(r.t[at:r.wordEnd(at)], `,;"'`))
	}
	if strings.HasPrefix(r.t[start:end], "<") {
		end = start // a redaction, or what a command's help writes for a value
	}
	return r.closed(p, start, end)
}

func (r *valueReader) closed(p Pair, start, end int) Pair {
	p.Start, p.End = start, end
	p.Value = r.t[start:end]
	p.First = strings.Trim(p.Value, "<>")
	p.Last = r.endsClause(end) || start > 0 && (r.t[start-1] == '"' || r.t[start-1] == '\'')
	return p
}

func (r *valueReader) endsClause(at int) bool {
	rest := strings.TrimLeft(r.t[at:], " \t\"'")
	return rest == "" || strings.IndexByte("\r\n,;", rest[0]) >= 0
}

func (r *valueReader) freely(p Pair, at int) Pair {
	stop := r.pairEnd(at)
	const between = " \t,;&|"
	p.Value = strings.TrimRight(r.t[at:stop], between)
	for _, b := range []string{"()", "[]", "{}"} { // of what stands around the pair
		if strings.HasSuffix(p.Value, b[1:]) && !strings.Contains(p.Value, b[:1]) {
			p.Value = strings.TrimRight(p.Value, b[1:]+between)
		}
	}
	p.Start, p.End, p.Loose = at, at+len(p.Value), true
	p.First = strings.TrimRight(r.t[at:min(r.wordEnd(at), p.End)], ".,:;!?)]}>\"'&|\\")
	p.Last = at+len(p.First) == p.End || r.endsClause(at+len(p.First))
	return p
}

// quoted is where the value in quotes at at stands, whatever number of signs escapes them. A quote that a letter or a digit
// follows is part of the value. Where nothing closes it, start is after the quote.
func (r *valueReader) quoted(at int) (start, end int, ok bool) {
	t := r.t
	i := at
	for i < len(t) && t[i] == '\\' {
		i++
	}
	if i == len(t) || t[i] != '"' && t[i] != '\'' {
		return at, 0, false
	}
	quote, depth := t[i], i-at
	start = i + 1
	look := func() int {
		line, escapes := r.lineEnd(start), 0
		for k := start; k < line; k++ {
			if t[k] == '\\' {
				escapes++
				continue
			}
			// One with fewer signs before it closes a text around this one.
			if t[k] == quote && (escapes < depth || escapes%(2*(depth+1)) == depth && textset.EndsWord(t, k+1)) {
				return k
			}
			escapes = 0
		}
		return line
	}
	var k int
	if depth < len(r.quotes[0]) {
		k = r.quotes[quote&1][depth].find(start, look)
	} else {
		k = look()
	}
	if k == len(t) || t[k] != quote {
		return start, 0, false
	}
	for end = k; end > start && t[end-1] == '\\' && k-end < depth; end-- {
	}
	return start, end, true
}

// bracketed is where the value in brackets at at stands. Pairs in brackets are read by themselves, and a word in angle brackets
// says what would stand there.
func (r *valueReader) bracketed(at int) (start, end int, ok bool) {
	t := r.t
	if at == len(t) {
		return 0, 0, false
	}
	k := strings.IndexByte("[({<", t[at])
	if k < 0 {
		return 0, 0, false
	}
	i := r.closes[k].find(at+1, func() int {
		line := r.lineEnd(at)
		for i := at + 1; i < line; i++ {
			if t[i] == "])}>"[k] && textset.EndsWord(t, i+1) {
				return i
			}
		}
		return line
	})
	if i == len(t) || t[i] != "])}>"[k] {
		return 0, 0, false
	}
	in := strings.TrimLeft(t[at+1:i], blanks)
	pairs := k == 2 && strings.HasPrefix(strings.TrimLeft(in, `\`), `"`) || nextPair.MatchString(" "+in)
	if pairs || k == 3 && (!strings.ContainsAny(in, "0123456789") || strings.ContainsAny(in, "=:<")) {
		return at, at, true
	}
	if start, end, ok := r.quoted(i - len(in)); ok {
		return start, end, true // the first of a list
	}
	if k == 3 {
		return at, i + 1, true // what is written for the value stands in such brackets itself
	}
	return at + 1, i, true
}

// Commands is the passwords in the options of ipmitool, sshpass, curl, smbclient and rpcclient, whose names do not tell of
// one.
func Commands(t string) []Pair {
	if !HasFold(t, "ipmitool", "sshpass", "curl", "smbclient", "rpcclient") {
		return nil
	}
	var out []Pair
	r := valueReader{t: t}
	for _, m := range commandForm.FindAllStringSubmatchIndex(t, -1) {
		i := 2
		for m[i] < 0 {
			i += 2
		}
		if p := r.word(Pair{Name: t[m[i]:m[i+1]]}, m[1]); p.Value != "" && !credential.Marked(p.Value) {
			out = append(out, p)
		}
	}
	return out
}

// Candidates is what the value v of a pair may be. If it is loose, that is its first word, that up to the first sign, and all of
// it, unless it is long.
func Candidates(v string, loose bool) []string {
	if !loose {
		return []string{v}
	}
	first, _, _ := strings.Cut(v, " ")
	first = strings.Trim(first, `"'<>`)
	out := []string{first, strings.TrimRight(first, ".,:;!?)]}>\"'&|\\")}
	if i := strings.IndexAny(first, tight); i > 0 {
		out = append(out, first[:i])
	}
	if len(v) <= maxReading {
		out = append(out, v)
	}
	return out
}

// HasFold says whether t holds one of words, which are lower case and not empty, whatever the case of t. It is much faster than
// an expression.
func HasFold(t string, words ...string) bool { return indexFold(t, words...) >= 0 }

func indexFold(t string, words ...string) int {
	for i := range len(t) {
		for _, w := range words {
			if lower(t[i]) == w[0] && len(t)-i >= len(w) && strings.EqualFold(t[i:i+len(w)], w) {
				return i
			}
		}
	}
	return -1
}

func lower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + 'a' - 'A'
	}
	return b
}

// mixed says whether v is of eight characters or more, a letter and a digit among them.
func mixed(v string) bool {
	return utf8.RuneCountInString(v) >= 8 && strings.ContainsAny(v, "0123456789") && strings.ContainsFunc(v, unicode.IsLetter)
}

func alphanumeric(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
