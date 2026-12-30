// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// firstPass reads r to its end, and says whether its output has to be read again.
func firstPass(r io.Reader) ([]byte, bool, error) {
	b, err := io.ReadAll(r)
	if err == ErrAgain {
		return b, true, nil
	}
	return b, false, err
}

// Whoever copies a stream that needs a second pass gets an error, also where the source failed. The error of the source is there
// too, and the start of a secret before it is not.
func TestErrAgain(t *testing.T) {
	const token = "tok-0123456789abcdef"
	key := NewKey("fake-pass", []byte("salt"))
	for _, c := range []struct {
		body, want string
		again      bool
	}{
		{`{"L":"` + token + `x","A":"` + token + `","B":"tok-01`, `{"L":"` + token + `x","A":"<redacted:20>","B":"`, true},
		{`{"A":"other"}`, `{"A":"other"}`, false},
		{"", "", false},
	} {
		for _, end := range []error{io.EOF, io.ErrUnexpectedEOF} {
			var s Scrub
			s.Recall(key, []Digest{key.Digest(token)})
			r := s.Reader(io.MultiReader(strings.NewReader(c.body), iotest.ErrReader(end)))
			var out strings.Builder
			_, err := io.Copy(&out, r)
			want := c.want
			if c.again {
				want += map[error]string{io.EOF: "tok-01", io.ErrUnexpectedEOF: "<redacted:6>"}[end]
			}
			if out.String() != want {
				t.Errorf("%q, which ends with %v, became %q, want %q", c.body, end, out.String(), want)
			}
			if errors.Is(err, ErrAgain) != c.again || errors.Is(err, end) != (end != io.EOF) ||
				err == nil != (!c.again && end == io.EOF) {
				t.Errorf("%q, which ends with %v: %v", c.body, end, err)
			}
			if _, later := r.Read(make([]byte, 1)); err != nil && later != err {
				t.Errorf("read once more it ends with %v, and not with %v", later, err)
			}
		}
	}
}

// A Common after a Scrub passes ErrAgain on. The text is whole then, so its end is not taken for the start of a secret.
func TestErrAgainThroughCommon(t *testing.T) {
	const token = "tok-0123456789abcdef"
	key := NewKey("fake-pass", []byte("salt"))
	for end, want := range map[error]string{io.EOF: "adm", io.ErrUnexpectedEOF: "<redacted:3>"} {
		var s Scrub
		s.Recall(key, []Digest{key.Digest(token)})
		var c Common
		c.Add("admin")
		body := `x "` + token + `" adm`
		got, err := io.ReadAll(c.Reader(s.Reader(io.MultiReader(strings.NewReader(body), iotest.ErrReader(end)))))
		if string(got) != `x "<redacted:20>" `+want || !errors.Is(err, ErrAgain) || end != io.EOF && !errors.Is(err, end) {
			t.Errorf("which ends with %v: %q, %v", end, got, err)
		}
	}
}
