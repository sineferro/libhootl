// SPDX-License-Identifier: BSD-3-Clause

package wire

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/sineferro/libhootl/files/bounded"
)

func TestRequestLength(t *testing.T) {
	read := func(head string) (*IncomingRequest, error) {
		return ReadRequest(bufio.NewReader(strings.NewReader("POST /x HTTP/1.1\r\n" + head + "\r\n12345")))
	}
	for _, c := range []struct {
		name, head string
		want       int64
		body       string
	}{
		{"none declared, which is not zero", "Host: b\r\n", -1, ""},
		{"zero declared", "Content-Length: 0\r\n", 0, ""},
		{"one declared", "Content-Length: 5\r\n", 5, "12345"},
		{"another case", "content-length: 3\r\n", 3, "123"},
		{"twice, agreeing", "Content-Length: 5\r\ncontent-length: 5\r\n", 5, "12345"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := read(c.head)
			if err != nil || r.Length != c.want {
				t.Fatalf("Length = %d, %v; want %d", r.Length, err, c.want)
			}
			if body := readAll(t, r); body != c.body {
				t.Fatalf("body %q, want %q", body, c.body)
			}
		})
	}
	for _, c := range []struct {
		name, head string
		coded      bool
	}{
		{"twice, conflicting", "Content-Length: 5\r\ncontent-length: 6\r\n", false},
		{"not a number", "Content-Length: 5x\r\n", false},
		{"chunked", "Transfer-Encoding: chunked\r\n", true},
		{"chunked beside a length", "Content-Length: 5\r\ntransfer-encoding: chunked\r\n", true},
	} {
		t.Run("refused with the head: "+c.name, func(t *testing.T) {
			r, err := read(c.head)
			if !errors.Is(err, ErrMalformed) || errors.Is(err, ErrTransferEncoding) != c.coded {
				t.Fatalf("ReadRequest = %v; want ErrMalformed, and ErrTransferEncoding %v", err, c.coded)
			}
			if r == nil || r.Target != "/x" || len(r.Headers) == 0 || r.Body != nil {
				t.Fatalf("ReadRequest = %+v; want the head and no body", r)
			}
		})
	}
}

// source counts how often it is read.
type source struct {
	r     io.Reader
	reads int
}

func (s *source) Read(p []byte) (int, error) {
	s.reads++
	return s.r.Read(p)
}

func TestCapped(t *testing.T) {
	for name, c := range map[string]struct {
		src  io.Reader
		most int64
		want string
		err  error
	}{
		"a body that ends within the cap": {strings.NewReader("abc"), 8, "abc", io.EOF},
		"a body that ends at the cap":     {strings.NewReader("abc"), 3, "abc", io.EOF},
		"a body over the cap":             {strings.NewReader("abcdef"), 3, "abc", bounded.ErrTooLong},
		"a body that fails": {io.MultiReader(strings.NewReader("ab"), iotest.ErrReader(io.ErrUnexpectedEOF)), 8,
			"ab", io.ErrUnexpectedEOF},
		"a body that fails at the cap": {io.MultiReader(strings.NewReader("ab"), iotest.ErrReader(io.ErrUnexpectedEOF)), 2,
			"ab", io.ErrUnexpectedEOF},
	} {
		t.Run(name+": says so, then reads the source no more", func(t *testing.T) {
			src := &source{r: c.src}
			body := &capped{r: src, most: c.most}
			got, err := io.ReadAll(body)
			if err == nil {
				err = io.EOF
			}
			if !errors.Is(err, c.err) || string(got) != c.want {
				t.Fatalf("read %q, %v; want %q, %v", got, err, c.want, c.err)
			}
			reads := src.reads
			if n, err := body.Read(make([]byte, 8)); n != 0 || !errors.Is(err, c.err) || src.reads != reads {
				t.Fatalf("a read past the end = %d, %v with %d more source reads; want 0, %v and none", n, err,
					src.reads-reads, c.err)
			}
		})
	}
}
