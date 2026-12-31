// SPDX-License-Identifier: BSD-3-Clause

package credential

import "strings"

// Span is a part of a text, from the byte at Start to the one before End.
type Span struct{ Start, End int }

// redactSpans returns text with a redaction in place of each of spans, which are in order and do not overlap, as Find and
// PrivateKeys give them.
func redactSpans(text string, spans []Span) string {
	if len(spans) == 0 {
		return text
	}
	return string(appendRedacted(nil, text, spans))
}

func appendRedacted[T string | []byte](dst []byte, text T, spans []Span) []byte {
	last := 0
	for _, s := range spans {
		dst = append(dst, text[last:s.Start]...)
		dst = append(dst, Redaction(s.End-s.Start)...)
		last = s.End
	}
	return append(dst, text[last:]...)
}

const (
	keyBegin = "-----BEGIN "
	keyEnd   = "-----END "
	keyLabel = "PRIVATE KEY-----"
)

// PrivateKeys finds the private keys that text holds as PEM writes them, such as an RSA PRIVATE KEY, by their form alone. Each
// runs from its BEGIN line, which may start in the middle of a line, to the end of its END line. A key without that line runs to
// the end of the text, as one does that a log has cut off.
func PrivateKeys(text string) []Span {
	if !strings.Contains(text, keyLabel) {
		return nil
	}
	var out []Span
	for at := 0; ; {
		i := strings.Index(text[at:], keyBegin)
		if i < 0 {
			return out
		}
		i += at
		named := i + len(keyBegin)
		n := strings.Index(text[named:], "-----")
		if n < 0 {
			return out
		}
		at = named + n + len("-----")
		label := text[named:at]
		if !strings.HasSuffix(label, keyLabel) || strings.Contains(label, "\n") {
			at = i + 1 // the BEGIN of a key may stand within the line of another BEGIN
			continue
		}
		end := len(text)
		if k := strings.Index(text[at:], keyEnd+label); k >= 0 {
			end = at + k + len(keyEnd) + len(label)
		}
		out = append(out, Span{i, end})
		at = end
	}
}
