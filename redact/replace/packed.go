// SPDX-License-Identifier: BSD-3-Clause

package replace

import (
	"encoding/base64"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sineferro/libhootl/redact/credential"
)

// Run is a run of base64 that holds a text.
type Run struct {
	Start, End int  // where it stands now, in Result.Text or in what In is of
	URL        bool // it is in the alphabet of URLs
	Bare       bool // it has no = at its end where one belongs
	// Width is the length of its lines, and Break what is between them. Of a run on one line they are 0 and "".
	Width   int
	Break   string
	Escapes []Escape // as in a Form
	In      *Run     // the run that it is itself in
}

// Write encodes text as the run was encoded.
func (r Run) Write(text string) string {
	out := r.encoding().EncodeToString([]byte(text))
	if r.Width > 0 {
		out = strings.Join(slices.Collect(chunks(out, r.Width)), r.Break)
	}
	for _, e := range r.Escapes {
		out = e.write(out)
	}
	return out
}

func chunks(t string, width int) func(func(string) bool) {
	return func(yield func(string) bool) {
		for ; len(t) > width; t = t[width:] {
			if !yield(t[:width]) {
				return
			}
		}
		yield(t)
	}
}

func (r Run) encoding() *base64.Encoding {
	switch {
	case r.URL && r.Bare:
		return base64.RawURLEncoding
	case r.URL:
		return base64.URLEncoding
	case r.Bare:
		return base64.RawStdEncoding
	}
	return base64.StdEncoding
}

// within is r, the place of a run or nil, in the run outer.
func (r *Run) within(outer *Run) *Run {
	if r == nil {
		return outer
	}
	in := *r
	in.In = r.In.within(outer)
	return &in
}

// moved is r with its outermost run counted from a later start.
func (r *Run) moved(by int) *Run {
	out := *r
	if r.In != nil {
		out.In = r.In.moved(by)
	} else {
		out.Start, out.End = r.Start+by, r.End+by
	}
	return &out
}

// minPacked is the shortest run of base64 that is read: that of the shortest secret that is sought.
const minPacked = 6

// widths are those of the lines that encoders write. Lines of any other are read one by one.
var widths = []int{60, 64, 72, 76}

func inBase64(c byte) bool { return alnum(c) || strings.IndexByte("+/-_", c) >= 0 }

// line is a stretch of base64 on one line, with the signs that fill it up. Its text ends at ends.
type line struct{ start, ends, end int }

// eachPacked calls f with each run of t of the letters of base64, as the lines that it is on.
func eachPacked(t string, f func([]line)) {
	var lines []line
	for i := 0; i < len(t); {
		if !inBase64(t[i]) {
			i++
			continue
		}
		lines = lines[:0]
		for {
			l := line{start: i}
			for i < len(t) && inBase64(t[i]) {
				i++
			}
			l.ends = i
			for i < len(t) && t[i] == '=' {
				i++
			}
			l.end = i
			lines = append(lines, l)
			next := i
			for next < len(t) && strings.IndexByte("\r\n \t", t[next]) >= 0 {
				next++
			}
			if next == len(t) || next == i || !inBase64(t[next]) || strings.IndexByte(t[i:next], '\n') < 0 {
				break
			}
			i = next
		}
		f(lines)
	}
}

// packed finds the runs of base64 in t whose text changes when its values are replaced, what is left in the others, and where all
// of them are.
func (w *work) packed(t string) (out []match, left []Found, read [][2]int) {
	if w.depth >= maxPacked {
		return nil, nil, nil
	}
	// try reads t[start:end] as one run, whose text ends at ends, and says whether it is one.
	try := func(start, ends, end int, run Run) bool {
		text, ok := run.read(t[start:end])
		if !ok {
			return false
		}
		read = append(read, [2]int{start, end})
		res := w.r.text(text, w.depth+1)
		for _, v := range res.Learned {
			w.learn(v)
		}
		run.Start, run.End = start, end
		if password := w.passwordOf(res.Text); password > 0 {
			sub := work{r: w.r, text: res.Text}
			hidden := credential.Redaction(len(res.Text) - password)
			value, kind, _ := w.r.onlyAt(res.Text[password:])
			sub.write([]edit{{password, len(res.Text), hidden, []Found{{End: len(hidden), Value: value, Kind: kind}}}})
			res.Text, res.Replaced = sub.text, append(res.Replaced, sub.replaced()...)
		}
		if len(res.Replaced) > 0 {
			out = append(out, match{start: start, end: end, value: -1, text: run.Write(res.Text), inner: res.Replaced, run: &run,
				rank: packed})
			return true
		}
		for _, f := range res.Left {
			outer := run
			f.In = f.In.within(&outer)
			left = append(left, f)
		}
		return true
	}
	eachPacked(t, func(lines []line) {
		first, last := lines[0], lines[len(lines)-1]
		if run, ok := wrapped(t, lines); ok {
			if try(first.start, last.ends, last.end, run) {
				return
			}
			// The last line may be a word of the text behind the run.
			if n := len(lines) - 1; n > 1 && try(first.start, lines[n-1].ends, lines[n-1].end, run) {
				lines = lines[n:]
			} else if _, ok := new(Run).read(t[first.start:first.end]); !ok {
				return // bytes, of which a single line may read as text
			}
		}
		for _, l := range lines {
			if l.end-l.start < minPacked || try(l.start, l.ends, l.end, Run{}) {
				continue
			}
			// It may be a segment of a path, or stand behind a dash.
			for i := l.start; i < l.ends; {
				j := i
				for j < l.ends && alnum(t[j]) {
					j++
				}
				end := j
				if j == l.ends {
					end = l.end
				}
				if end-i >= minPacked && end-i < l.end-l.start {
					try(i, j, end, Run{})
				}
				i = j + 1
			}
		}
	})
	return out, left, read
}

// wrapped is the form of a run on several lines, if all but the last are as long and break in the same way.
func wrapped(t string, lines []line) (Run, bool) {
	if len(lines) < 2 {
		return Run{}, false
	}
	r := Run{Width: lines[0].end - lines[0].start, Break: t[lines[0].end:lines[1].start]}
	if !slices.Contains(widths, r.Width) {
		return Run{}, false
	}
	for i, l := range lines {
		if size := l.end - l.start; size > r.Width || i < len(lines)-1 &&
			(size != r.Width || l.ends != l.end || t[l.end:lines[i+1].start] != r.Break) {
			return Run{}, false
		}
	}
	return r, true
}

// read is what the run packed holds, if that is a text. It sets how the run is encoded.
func (r *Run) read(packed string) (string, bool) {
	if r.Width > 0 {
		packed = strings.ReplaceAll(packed, r.Break, "")
	}
	bare := strings.TrimRight(packed, "=")
	r.URL = strings.ContainsAny(packed, "-_")
	r.Bare = bare == packed && len(packed)%4 != 0
	b, err := r.encoding().DecodeString(packed)
	if err != nil || !utf8.Valid(b) {
		return "", false
	}
	text := string(b)
	if strings.ContainsFunc(text, func(c rune) bool { return unicode.IsControl(c) && !strings.ContainsRune("\t\r\n", c) }) {
		return "", false
	}
	return text, r.encoding().EncodeToString(b) == packed
}

// passwordOf is where in text, which was in base64, the password of user:password starts if it is an ordinary word, or 0. So a
// client sends a login.
func (w *work) passwordOf(text string) int {
	user, password, ok := strings.Cut(text, ":")
	if _, _, only := w.r.onlyAt(password); !ok || !only || strings.ContainsAny(user, " \t\n") {
		return 0
	}
	return len(user) + 1
}
