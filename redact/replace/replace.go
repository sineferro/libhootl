// SPDX-License-Identifier: BSD-3-Clause

package replace

import (
	"errors"
	"fmt"
	"slices"

	"github.com/sineferro/libhootl/redact/credential"
)

const (
	// maxValues bounds the bytes of all values, and maxSecrets those of the secrets that are sought, as each byte of a secret
	// takes some 200 of memory.
	maxValues  = 256 << 20
	maxSecrets = 1 << 20
	// maxText is the longest text that is read. A longer one is hidden whole.
	maxText = 1 << 30
	// maxPacked is how many times base64 within base64 is read.
	maxPacked = 2
	// maxPasses bounds how often a text is read anew, as a value that was replaced may have been what touched another.
	maxPasses = 3
)

// The errors of New and With. None quotes a value.
var (
	// ErrSame means that two values would become one, so that nobody could tell them apart any more.
	ErrSame = errors.New("replace: two values would become one")
	// ErrValue means that a number or an address is none, or is to become one of another kind.
	ErrValue = errors.New("replace: not a number or an address that the other can stand for")
	// ErrTooMuch means that the values, or the secrets among them, have too many bytes.
	ErrTooMuch = errors.New("replace: too many bytes of values")
)

// Options say what a caller knows of its texts. The zero value knows nothing.
type Options struct {
	// Logins finds what is hidden of the URLs in a text before all else is looked for. If it is nil, it is every user, password
	// and value of a query that redact/texturl finds, and what may be a login. A Match without a Now may be the half of a secret
	// with an @ in it, and is hidden with the rest of that.
	Logins func(text string) []Match
	// Also finds what a caller knows to look for by other means than its text, such as each address by its form.
	Also func(text string) []Match
	// Keep is asked once for each text that is read, which has its escapes undone, and what it returns of each place in it that
	// would be replaced. True keeps what stands there, and the values that overlap it.
	Keep func(text string) func(Found) bool
}

// Match is what a caller found in a text, and what is to stand there.
type Match struct {
	Start, End int
	Kind       string
	Now        string // if it is empty, a redaction
}

// Why says why a value was left.
type Why uint8

// The reasons.
const (
	Kept  Why = iota + 1 // Options.Keep said so
	Glued                // it stands within a longer word, where it may be by chance
	Word                 // it is an ordinary word, and nothing says that it is the value
)

// Found is a place where a value stands or stood.
type Found struct {
	Start, End int    // of what stands there now, in Result.Text, or in what In is of
	Value      int    // the index of the value among those of New and then of each With, or -1 where it is not known which
	Kind       string // of the value
	Form       Form
	In         *Run // the base64 that the place is in
	Why        Why  // of a place that was left
}

// Place is where f stands in Result.Text, or where the outermost base64 does that holds it.
func (f Found) Place() (start, end int) {
	if f.In == nil {
		return f.Start, f.End
	}
	r := f.outermost()
	return r.Start, r.End
}

// Moved is f as it is once what stands before it in the text has grown by so many bytes.
func (f Found) Moved(by int) Found {
	if f.In == nil {
		f.Start, f.End = f.Start+by, f.End+by
		return f
	}
	f.In = f.In.moved(by)
	return f
}

// Result is a text with its values replaced.
type Result struct {
	Text           string
	Replaced, Left []Found // each in order
	// Learned are secrets that the text itself confirmed, as the password of a URL, and that are none of the values. Where else
	// one stands it is left, and not told of: give them to With, and read this text and the others with that.
	Learned []Value
}

// Replacer replaces values. It never changes, so many goroutines may use one.
type Replacer struct {
	o       Options
	sets    []*set
	values  int // how many
	bytes   int
	secrets int
}

// New returns a Replacer of values. Of several with one text the first stands.
//
// What stands in place of a value should be none of the values: a text that is read twice would change again.
func New(values []Value, o Options) (*Replacer, error) {
	return (&Replacer{o: o}).With(values...)
}

// With returns a Replacer that knows more values than r, which stays as it is. It costs what the new values do, and now and then
// more: few large sets are searched faster than many small ones.
func (r *Replacer) With(more ...Value) (*Replacer, error) {
	out := *r
	for i, v := range more {
		if !valid(v) {
			return nil, fmt.Errorf("%w: value %d", ErrValue, r.values+i)
		}
		out.bytes += len(v.Text)
		for _, t := range v.also {
			out.bytes += len(t)
		}
		if v.sort == asSecret && !v.Only {
			out.secrets += len(v.Text)
		}
	}
	if out.bytes > maxValues || out.secrets > maxSecrets {
		return nil, ErrTooMuch
	}
	out.values += len(more)
	out.sets = slices.Clone(r.sets)
	more = slices.Clone(more)
	for n := len(out.sets); n > 0 && len(out.sets[n-1].values) <= len(more); n-- {
		more = slices.Concat(out.sets[n-1].values, more)
		out.sets = out.sets[:n-1]
	}
	s := newSet(out.values-len(more), more)
	if err := out.apart(s); err != nil {
		return nil, err
	}
	out.sets = append(out.sets, s)
	return &out, nil
}

// Under is r with other options.
func (r *Replacer) Under(o Options) *Replacer {
	out := *r
	out.o = o
	return &out
}

// apart refuses s if one of its values becomes what another one does.
func (r *Replacer) apart(s *set) error {
	for i := range s.values {
		v := &s.values[i]
		if v.now == "" {
			continue
		}
		for _, o := range append(r.sets[:len(r.sets):len(r.sets)], s) {
			if k, ok := o.became[key(v.now)]; ok && key(o.values[k].Text) != key(v.Text) {
				return fmt.Errorf("%w: values %d and %d", ErrSame, o.from+int(k), s.from+i)
			}
		}
	}
	return nil
}

// Text returns t with the values replaced.
func (r *Replacer) Text(t string) Result { return r.text(t, 0) }

// Find returns where the values stand in t, whether Text would replace them or leave them. It gives a place in base64 as the
// whole of that. It does not tell of what Text knows by its place alone, which are the logins of URLs, private keys and ordinary
// words, nor of a value that is within a longer word in base64. The Left of Text has the last two.
func (r *Replacer) Find(t string) []Found {
	if len(t) > maxText {
		return []Found{{End: len(t), Value: -1}}
	}
	w := work{r: r, text: t}
	var out []Found
	for _, v := range readings(t) {
		for _, m := range append(w.matches(v.text), w.glued(v.text)...) {
			start, end, escapes := v.place(m.start, m.end)
			m.form.Escapes = escapes
			out = append(out, Found{Start: start, End: end, Value: m.value, Kind: m.kind, Form: m.form})
		}
	}
	return inOrder(out)
}

func (r *Replacer) text(t string, depth int) Result {
	if len(t) > maxText {
		n := credential.Redaction(len(t))
		return Result{Text: n, Replaced: []Found{{End: len(n), Value: -1}}}
	}
	w := work{r: r, text: t, depth: depth}
	w.logins()
	for range maxPasses {
		if !w.pass() {
			break
		}
		if w.isWritten() {
			return Result{Text: w.text, Replaced: w.replaced(), Learned: w.learned}
		}
	}
	w.confirmed()
	w.keys()
	return Result{Text: w.text, Replaced: w.replaced(), Left: w.left(), Learned: w.learned}
}
