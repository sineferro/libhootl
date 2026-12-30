// SPDX-License-Identifier: BSD-3-Clause

package wire

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/files/bounded"
)

func readAll(t *testing.T, r *IncomingRequest) string {
	t.Helper()
	if r.Body == nil {
		t.Fatal("Body is nil")
	}
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	return string(b)
}

func TestReadRequest(t *testing.T) {
	t.Run("keeps header order, case, duplicates and raw lines, and the raw body", func(t *testing.T) {
		raw := "POST /things/v1/SessionService/Sessions HTTP/1.1\r\n" +
			"Host: peer\r\nX-Dup: 1\r\nx-dup: 2\r\nX-Pad:\t two  \r\nContent-Length: 5\r\n\r\n{ } \n"
		r, err := ReadRequest(bufio.NewReader(strings.NewReader(raw)))
		if err != nil {
			t.Fatal(err)
		}
		if r.Method != "POST" || r.Target != "/things/v1/SessionService/Sessions" || r.Proto != "HTTP/1.1" {
			t.Fatalf("request line = %q %q %q", r.Method, r.Target, r.Proto)
		}
		want := []Header{
			{Name: "Host", Value: "peer", Raw: "Host: peer"},
			{Name: "X-Dup", Value: "1", Raw: "X-Dup: 1"},
			{Name: "x-dup", Value: "2", Raw: "x-dup: 2"},
			{Name: "X-Pad", Value: "two", Raw: "X-Pad:\t two  "},
			{Name: "Content-Length", Value: "5", Raw: "Content-Length: 5"},
		}
		if !reflect.DeepEqual(r.Headers, want) {
			t.Fatalf("headers = %q, want %q", r.Headers, want)
		}
		if got := readAll(t, r); got != "{ } \n" {
			t.Fatalf("body = %q", got)
		}
	})

	t.Run("the target is kept raw", func(t *testing.T) {
		target := "/things/v1/Systems/../Chassis/%2F?$expand=.($levels=2)&x=%20"
		r, err := ReadRequest(bufio.NewReader(strings.NewReader("GET " + target + " HTTP/1.1\r\nHost: peer\r\n\r\n")))
		if err != nil {
			t.Fatal(err)
		}
		if r.Target != target {
			t.Fatalf("target = %q, want %q", r.Target, target)
		}
	})

	t.Run("the body stops at Content-Length, so pipelined requests read in turn", func(t *testing.T) {
		raw := "POST /a HTTP/1.1\r\nContent-Length: 3\r\n\r\nabc" +
			"GET /b HTTP/1.1\r\nHost: peer\r\n\r\n" +
			"PATCH /c HTTP/1.1\r\nContent-Length: 2\r\n\r\nxy"
		br := bufio.NewReader(strings.NewReader(raw))
		for _, w := range []struct{ method, target, body string }{
			{"POST", "/a", "abc"}, {"GET", "/b", ""}, {"PATCH", "/c", "xy"},
		} {
			r, err := ReadRequest(br)
			if err != nil {
				t.Fatalf("%s %s: %v", w.method, w.target, err)
			}
			if r.Method != w.method || r.Target != w.target {
				t.Fatalf("read %s %s, want %s %s", r.Method, r.Target, w.method, w.target)
			}
			if got := readAll(t, r); got != w.body {
				t.Fatalf("%s body = %q, want %q", w.target, got, w.body)
			}
		}
		if _, err := ReadRequest(br); err != io.EOF {
			t.Fatalf("ReadRequest at a clean end of stream = %v, want io.EOF", err)
		}
	})

	t.Run("the body streams: bytes are readable before the rest arrive", func(t *testing.T) {
		pr, pw := io.Pipe()
		t.Cleanup(func() { pr.Close(); pw.Close() })
		go io.WriteString(pw, "PUT /upload HTTP/1.1\r\nContent-Length: 6\r\n\r\nabc")
		// The test sends "def" only after "abc" was read, so a reader that waits for the whole body never returns.
		type result struct {
			r   *IncomingRequest
			err error
		}
		got := make(chan result, 1)
		go func() {
			r, err := ReadRequest(bufio.NewReader(pr))
			if err == nil && r.Body != nil {
				buf := make([]byte, 3)
				if _, err = io.ReadFull(r.Body, buf); err == nil && string(buf) != "abc" {
					err = io.ErrUnexpectedEOF
				}
			}
			got <- result{r, err}
		}()
		var res result
		select {
		case res = <-got:
		case <-time.After(2 * time.Second):
			t.Fatal("ReadRequest or the first body bytes blocked until the whole body arrived")
		}
		if res.err != nil {
			t.Fatal(res.err)
		}
		go func() { io.WriteString(pw, "def"); pw.Close() }()
		if rest := readAll(t, res.r); rest != "def" {
			t.Fatalf("rest = %q", rest)
		}
	})

	t.Run("framing headers are recognised without case", func(t *testing.T) {
		for _, name := range []string{"content-length", "cOnTeNt-LeNgTh"} {
			raw := "POST /a HTTP/1.1\r\n" + name + ": 3\r\n\r\nabcGET /b HTTP/1.1\r\n\r\n"
			br := bufio.NewReader(strings.NewReader(raw))
			r, err := ReadRequest(br)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if got := readAll(t, r); got != "abc" {
				t.Fatalf("%s: body = %q, want abc", name, got)
			}
			next, err := ReadRequest(br)
			if err != nil || next.Target != "/b" {
				t.Fatalf("%s: next request = %+v, %v; want GET /b (no desync)", name, next, err)
			}
			if r.Headers[0].Name != name {
				t.Fatalf("%s: header name rewritten to %q", name, r.Headers[0].Name)
			}
		}
		for _, name := range []string{"TRANSFER-ENCODING"} {
			raw := "POST / HTTP/1.1\r\n" + name + ": chunked\r\n\r\n0\r\n\r\n"
			if _, err := ReadRequest(bufio.NewReader(strings.NewReader(raw))); err == nil {
				t.Errorf("%s: chunked request accepted", name)
			}
		}
	})

	t.Run("a partial request at end of stream is not io.EOF", func(t *testing.T) {
		for _, raw := range []string{"GET / HT", "GET / HTTP/1.1\r\nHost: peer\r\n"} {
			_, err := ReadRequest(bufio.NewReader(strings.NewReader(raw)))
			// The connection ended, and the request is not malformed. A server must not answer it with 400.
			if err == nil || err == io.EOF || errors.Is(err, ErrMalformed) {
				t.Errorf("ReadRequest(%q) = %v, want an I/O error, neither io.EOF nor ErrMalformed", raw, err)
			}
		}
	})

}

func TestRequestValidation(t *testing.T) {
	read := func(raw string, size int) error {
		_, err := ReadRequest(bufio.NewReaderSize(strings.NewReader(raw), size))
		return err
	}
	refused := map[string]string{
		"CR inside a header name":   "POST / HTTP/1.1\r\nContent-Length\r: 5\r\n\r\nhello",
		"bare CR in a value":        "GET / HTTP/1.1\r\nX: a\rb\r\n\r\n",
		"CR in the target":          "GET /a\rb HTTP/1.1\r\n\r\n",
		"separator in a method":     "GE(T / HTTP/1.1\r\n\r\n",
		"empty header name":         "GET / HTTP/1.1\r\n: a\r\n\r\n",
		"HTTP/2.0":                  "GET / HTTP/2.0\r\n\r\n",
		"line one byte over 64 KiB": "GET /" + strings.Repeat("a", 64<<10-13) + " HTTP/1.1\r\n\r\n",
		"257 headers":               "GET / HTTP/1.1\r\n" + strings.Repeat("a: x\r\n", 257) + "\r\n",
		"head over 1 MiB":           "GET / HTTP/1.1\r\n" + strings.Repeat("x: "+strings.Repeat("a", 59997)+"\r\n", 18) + "\r\n",
		"DEL in a value":            "GET / HTTP/1.1\r\nX: a\x7fb\r\n\r\n",
		"empty target":              "GET  HTTP/1.1\r\n\r\n",
		"no proto":                  "GET /\r\n\r\n",
		"header without colon":      "GET / HTTP/1.1\r\nHost peer\r\n\r\n",
		"space before colon":        "GET / HTTP/1.1\r\nHost : peer\r\n\r\n",
		"negative Content-Length":   "POST / HTTP/1.1\r\nContent-Length: -1\r\n\r\n",
		"conflicting lengths":       "POST / HTTP/1.1\r\nContent-Length: 1\r\nContent-Length: 2\r\n\r\nab",
		"signed Content-Length":     "POST / HTTP/1.1\r\nContent-Length: +3\r\n\r\nabc",
		"bare LF line ends":         "GET / HTTP/1.1\nHost: peer\n\n",
		"not an HTTP proto":         "GET / FTP/1.0\r\n\r\n",
		"a tab in the target":       "GET /a\tb HTTP/1.1\r\n\r\n",
	}
	for name, raw := range refused {
		for _, size := range []int{4096, 1 << 20} { // the limit of a line must not depend on the size of the buffer
			if err := read(raw, size); !errors.Is(err, ErrMalformed) ||
				!strings.HasPrefix(err.Error(), ErrMalformed.Error()+" request: ") {
				t.Errorf("%s (buffer %d): err = %v, want ErrMalformed naming the request", name, size, err)
			}
		}
	}
	accepted := map[string]string{
		"HTTP/1.0":                  "GET / HTTP/1.0\r\n\r\n",
		"token method":              "M-SEARCH * HTTP/1.1\r\n\r\n",
		"tab and obs-text in value": "GET / HTTP/1.1\r\nX: a\tb\xe9\r\n\r\n",
		"a 64 KiB line":             "GET /" + strings.Repeat("a", 64<<10-14) + " HTTP/1.1\r\n\r\n",
		"256 headers":               "GET / HTTP/1.1\r\n" + strings.Repeat("a: x\r\n", 256) + "\r\n",
		"a head just under 1 MiB":   "GET / HTTP/1.1\r\n" + strings.Repeat("x: "+strings.Repeat("a", 59997)+"\r\n", 17) + "\r\n",
		"every token character":     "!#$%&'*+-.^_`|~09azAZ / HTTP/1.1\r\n!#$%&'*+-.^_`|~09azAZ: v\r\n\r\n",
		"identical lengths":         "POST / HTTP/1.1\r\nContent-Length: 1\r\nContent-Length: 1\r\n\r\na",
	}
	for name, raw := range accepted {
		if err := read(raw, 4096); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	t.Run("a refused header line returns the request as far as it was read", func(t *testing.T) {
		for name, line := range map[string]string{
			"bare LF":      "\n",
			"control byte": "X: a\x00b\r\n",
			"too long":     "X: " + strings.Repeat("a", 64<<10) + "\r\n",
		} {
			r, err := ReadRequest(bufio.NewReader(strings.NewReader("GET /a HTTP/1.0\r\nHost: peer\r\n" + line + "\r\n")))
			host := Header{Name: "Host", Value: "peer", Raw: "Host: peer"}
			want := &IncomingRequest{Method: "GET", Target: "/a", Proto: "HTTP/1.0", Headers: []Header{host}}
			if !errors.Is(err, ErrMalformed) || !reflect.DeepEqual(r, want) {
				t.Errorf("%s: ReadRequest = %+v, %v; want %+v and ErrMalformed", name, r, err, want)
			}
		}
	})
	t.Run("a refused request line returns no request", func(t *testing.T) {
		r, err := ReadRequest(bufio.NewReader(strings.NewReader("GET /a\x00 HTTP/1.0\r\n\r\n")))
		if !errors.Is(err, ErrMalformed) || r != nil {
			t.Fatalf("ReadRequest = %+v, %v; want no request and ErrMalformed", r, err)
		}
	})
	t.Run("an I/O error is not ErrMalformed", func(t *testing.T) {
		boom := errors.New("connection reset")
		_, err := ReadRequest(bufio.NewReader(io.MultiReader(strings.NewReader("GET / HT"), errReader{boom})))
		if !errors.Is(err, boom) || errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want the I/O error and not ErrMalformed", err)
		}
	})
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// Programs store the texts of these errors, and look for the beginning when they read them. It must never change.
func TestErrorTexts(t *testing.T) {
	if got := []string{ErrMalformed.Error(), ErrInvalid.Error()}; !slices.Equal(got, []string{"wire: malformed",
		"wire: invalid message"}) {
		t.Errorf("the texts are %q", got)
	}
}

func TestWriteResponse(t *testing.T) {
	t.Run("writes exactly what it is given", func(t *testing.T) {
		var b bytes.Buffer
		err := WriteResponse(&b, &Response{
			Status: 503, Reason: "Service Unavailable",
			Headers: []Header{{Name: "Retry-After", Value: "120"}, {Name: "retry-after", Value: "60"}},
			Body:    []byte("busy"),
		})
		if err != nil {
			t.Fatal(err)
		}
		want := "HTTP/1.1 503 Service Unavailable\r\nRetry-After: 120\r\nretry-after: 60\r\n\r\nbusy"
		if b.String() != want {
			t.Fatalf("wrote %q, want %q", b.String(), want)
		}
	})
	t.Run("an empty reason and no headers add nothing", func(t *testing.T) {
		var b bytes.Buffer
		if err := WriteResponse(&b, &Response{Status: 204}); err != nil {
			t.Fatal(err)
		}
		if want := "HTTP/1.1 204 \r\n\r\n"; b.String() != want {
			t.Fatalf("wrote %q, want %q", b.String(), want)
		}
	})
	t.Run("a line holding a control byte, or a name that is no token, is refused, writing nothing", func(t *testing.T) {
		for name, r := range map[string]*Response{
			"CR in the reason":   {Status: 200, Reason: "O\rK"},
			"LF in a name":       {Status: 200, Reason: "OK", Headers: []Header{{Name: "X\nY", Value: "v"}}},
			"DEL in a raw line":  {Status: 200, Reason: "OK", Headers: []Header{{Raw: "X: \x7f"}}},
			"CRLF in a raw line": {Status: 200, Reason: "OK", Headers: []Header{{Raw: "X: a\r\nY: b"}}},
			// Some readers ignore the space, and would find two headers that say where the body ends.
			"a space after a name": {Status: 200, Reason: "OK",
				Headers: []Header{{Name: "Transfer-Encoding ", Value: "chunked"}}},
			"a tab after a name": {Status: 200, Reason: "OK", Headers: []Header{{Name: "Content-Length\t", Value: "4"}}},
			"an empty name":      {Status: 200, Reason: "OK", Headers: []Header{{Value: "v"}}},
		} {
			var head, whole bytes.Buffer
			if err := WriteHead(&head, r); !errors.Is(err, ErrInvalid) || head.Len() > 0 {
				t.Errorf("%s: WriteHead wrote %q, %v; want ErrInvalid and nothing written", name, head.String(), err)
			}
			if err := WriteResponse(&whole, r); !errors.Is(err, ErrInvalid) || whole.Len() > 0 {
				t.Errorf("%s: WriteResponse wrote %q, %v; want ErrInvalid and nothing written", name, whole.String(), err)
			}
		}
	})
	t.Run("tab and obs-text are written, and a raw line without a name", func(t *testing.T) {
		var b bytes.Buffer
		err := WriteResponse(&b, &Response{Status: 200, Reason: "O\tK\xe9", Headers: []Header{
			{Name: "X", Value: "a\tb\xff"}, {Raw: "Y: c"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if want := "HTTP/1.1 200 O\tK\xe9\r\nX: a\tb\xff\r\nY: c\r\n\r\n"; b.String() != want {
			t.Fatalf("wrote %q, want %q", b.String(), want)
		}
	})
	t.Run("a head that a broken device might send is written", func(t *testing.T) {
		for _, status := range []int{7, 99999, -1} {
			var b bytes.Buffer
			err := WriteHead(&b, &Response{Status: status, Reason: "OK", Headers: []Header{{Raw: "no colon"}, {Raw: "X : y"}}})
			want := "HTTP/1.1 " + strconv.Itoa(status) + " OK\r\nno colon\r\nX : y\r\n\r\n"
			if err != nil || b.String() != want {
				t.Errorf("WriteHead: %v, wrote %q; want %q", err, b.String(), want)
			}
		}
	})
	t.Run("WriteHead writes the head alone", func(t *testing.T) {
		var b bytes.Buffer
		err := WriteHead(&b,
			&Response{Status: 200, Reason: "OK", Headers: []Header{{Name: "Content-Length", Value: "4"}}, Body: []byte("skip")})
		if err != nil {
			t.Fatal(err)
		}
		if want := "HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\n"; b.String() != want {
			t.Fatalf("wrote %q, want %q", b.String(), want)
		}
	})
}

func TestWritable(t *testing.T) {
	for _, c := range []struct {
		name, value string
		want        bool
	}{
		{"X-Note!", "a\tb\xe9", true}, {"ETag", "", true}, {"Transfer-Encoding ", "chunked", false}, {"", "v", false},
		{"X(Y)", "v", false}, {"X", "a\x01b", false}, {"X", "a\r\nY: b", false}, {"X", "a\x7f", false},
	} {
		if got := Writable(c.name, c.value); got != c.want {
			t.Errorf("Writable(%q, %q) = %v, want %v", c.name, c.value, got, c.want)
		}
	}
}

type readOutcome struct {
	req                   *IncomingRequest
	eof, malformed, short bool
	coded                 bool // refused for its Transfer-Encoding
	body, rest            []byte
	bodyErr               error
}

func readFrom(t *testing.T, data []byte, size int) readOutcome {
	br := bufio.NewReaderSize(bytes.NewReader(data), size)
	req, err := ReadRequest(br)
	o := readOutcome{req: req, eof: err == io.EOF, coded: errors.Is(err, ErrTransferEncoding),
		malformed: errors.Is(err, ErrMalformed), short: errors.Is(err, io.ErrUnexpectedEOF)}
	if err != nil && !o.eof && !o.malformed && !o.short {
		t.Fatalf("ReadRequest(%q): %v, which is neither ErrMalformed nor a cut-short stream", data, err)
	}
	if err == nil {
		o.body, o.bodyErr = io.ReadAll(req.Body)
		o.rest, _ = io.ReadAll(br)
		req.Body = nil
	}
	return o
}

func FuzzReadRequest(f *testing.F) {
	for _, in := range []string{
		"GET /things/v1 HTTP/1.1\r\nHost: peer\r\nX-Dup: a\r\nx-dup:  b \t\r\n\r\n",
		"POST /s HTTP/1.0\r\ncontent-length: 3\r\nContent-Length: 3\r\n\r\nabcGET / HTTP/1.1\r\n\r\n",
		"POST /s HTTP/1.1\r\nContent-Length: 9\r\n\r\nabc",
		"POST /s HTTP/1.1\r\nContent-Length: 1\r\nContent-Length: 2\r\n\r\nab",
		"POST /s HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n",
		"POST /s HTTP/1.1\r\nTransfer-Encoding: gzip\r\nNo colon\r\n\r\n",
		"POST /s HTTP/1.1\r\nContent-Length: 0\r\n\r\nGET / HTTP/1.1\r\n\r\n",
		"GET /x HTTP/1.1\r\nNo colon\r\n\r\n",
		"GET /x HTTP/2.0\r\n\r\n",
		"GET  /x HTTP/1.1\r\n\r\n",
		"GET /x HTTP/1.1\r\nHost: \xff\xfe\r\n\r\n",
		"GET /x HTTP/1.1\r\nHost",
		"0 0 HTTP/1.0\r\n\n",
		"",
		"GET /" + strings.Repeat("a", maxLine) + " HTTP/1.1\r\n\r\n",
		"GET /x HTTP/1.1\r\n" + strings.Repeat("X: y\r\n", maxHeaders+1) + "\r\n",
	} {
		f.Add([]byte(in))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		o := readFrom(t, data, 4096)
		if small := readFrom(t, data, 16); !reflect.DeepEqual(o, small) {
			t.Fatalf("a 16-byte buffer reads %+v, a 4 KiB one %+v", small, o)
		}
		if o.eof != (len(data) == 0) {
			t.Fatalf("io.EOF is %v for %q", o.eof, data)
		}
		if o.malformed && o.req == nil {
			if i := bytes.Index(data, []byte("\r\n")); i >= 0 {
				alone := slices.Concat(data[:i+2], []byte("\r\n"))
				if readFrom(t, alone, 4096).req != nil {
					t.Fatalf("refused %q with no request, though its request line %q reads", data, data[:i])
				}
			}
		}
		if o.coded && (!o.malformed || o.req == nil) {
			t.Fatalf("a Transfer-Encoding refused with malformed %v and the request %+v", o.malformed, o.req)
		}
		if o.eof || o.malformed || o.short {
			return
		}
		req := o.req
		head := req.Method + " " + req.Target + " " + req.Proto + "\r\n"
		if !token(req.Method) || req.Target == "" || strings.ContainsFunc(req.Target, control) ||
			strings.Contains(req.Target, " ") {
			t.Fatalf("request line %q", head)
		}
		if len(req.Headers) > maxHeaders {
			t.Fatalf("%d headers", len(req.Headers))
		}
		length := -1
		for _, h := range req.Headers {
			name, value, _ := strings.Cut(h.Raw, ":")
			if name != h.Name || !token(name) || strings.Trim(value, " \t") != h.Value ||
				strings.ContainsFunc(h.Raw, control) || len(h.Raw) > maxLine {
				t.Fatalf("header %+v", h)
			}
			switch {
			case strings.EqualFold(name, "Transfer-Encoding"):
				t.Fatalf("Transfer-Encoding accepted: %q", data)
			case strings.EqualFold(name, "Content-Length"):
				n, err := strconv.Atoi(h.Value)
				if err != nil || n < 0 || h.Value[0] == '+' || length >= 0 && n != length {
					t.Fatalf("Content-Length %q accepted after %d", h.Value, length)
				}
				length = n
			}
			head += h.Raw + "\r\n"
		}
		head += "\r\n"
		if len(head) > maxHead+4 { // the request line's CRLF and the blank line are not counted
			t.Fatalf("a %d-byte head accepted", len(head))
		}
		if !bytes.HasPrefix(data, []byte(head)) {
			t.Fatalf("head %q is not the input's %q", head, data)
		}
		after := data[len(head):]
		if req.Length != int64(length) {
			t.Fatalf("Length = %d, want %d", req.Length, length)
		}
		length = max(length, 0)
		if length > len(after) {
			if o.bodyErr != io.ErrUnexpectedEOF || !bytes.Equal(o.body, after) {
				t.Fatalf("a body cut short read %q, %v", o.body, o.bodyErr)
			}
			return
		}
		if o.bodyErr != nil || !bytes.Equal(o.body, after[:length]) || !bytes.Equal(o.rest, after[length:]) {
			t.Fatalf("body %q (%v) then %q; want %q then %q", o.body, o.bodyErr, o.rest, after[:length], after[length:])
		}
	})
}

func token(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !strings.ContainsRune("!#$%&'*+-.^_`|~0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz", r)
	})
}

func control(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }

func FuzzWriteResponse(f *testing.F) {
	f.Add(200, "OK", "Content-Type", "application/json", "", []byte(`{"a": 1}`))
	f.Add(304, "", "ETag", `"1"`, "etag:  \"1\" ", []byte{})
	f.Add(99999, "", "X", "", "no colon", []byte{})
	f.Add(200, "OK", "", "", "no colon", []byte{})
	f.Add(200, "OK", "X", "changed", "X:  as read ", []byte{})
	f.Add(503, "Service Unavailable", "Retry-After", "120", "", []byte("\r\n\r\nHTTP/1.1 200 OK\r\n"))
	f.Add(200, "OK", "X", "a\x00b", "", []byte{})
	f.Add(200, "OK\r\nX: y", "X", "v", "", []byte{})
	f.Fuzz(func(t *testing.T, status int, reason, name, value, raw string, body []byte) {
		r := &Response{Status: status, Reason: reason, Body: body, Headers: []Header{
			{Name: name, Value: value, Raw: raw},
			{Name: "Content-Length", Value: strconv.Itoa(len(body))},
		}}
		written := name + ": " + value
		line, asRaw := written, raw != "" && name == ""
		if at, after, ok := strings.Cut(raw, ":"); asRaw || raw != "" && ok && at == name && strings.Trim(after, " \t") == value {
			line, asRaw = raw, true
		}
		var whole, head bytes.Buffer
		errWhole, errHead := WriteResponse(&whole, r), WriteHead(&head, r)
		if strings.ContainsFunc(reason+line, control) || !asRaw && !isToken(name) {
			if errWhole == nil || errHead == nil || whole.Len()+head.Len() > 0 {
				t.Fatalf("a control byte or a name that is no token in %q or %q wrote %q (%v) and %q (%v)",
					reason, line, whole.Bytes(), errWhole, head.Bytes(), errHead)
			}
			return
		}
		if errWhole != nil || errHead != nil {
			t.Fatal(errWhole, errHead)
		}
		if !bytes.Equal(whole.Bytes(), append(head.Bytes(), body...)) {
			t.Fatalf("WriteResponse %q is not WriteHead %q then the body", whole.Bytes(), head.Bytes())
		}
		lines := []string{"HTTP/1.1 " + strconv.Itoa(status) + " " + reason, line, "Content-Length: " + strconv.Itoa(len(body)),
			""}
		rest := whole.String()
		for _, want := range lines {
			got, after, ok := strings.Cut(rest, "\r\n")
			if !ok || got != want {
				t.Fatalf("line %q, want %q, in %q", got, want, whole.String())
			}
			rest = after
		}
		if rest != string(body) {
			t.Fatalf("after the head %q, want the %d-byte body %q", rest, len(body), body)
		}
	})
}

func FuzzRequestRoundTrip(f *testing.F) {
	f.Add("POST", "/things/v1/SessionService/Sessions?x=%2F", "HTTP/1.1", "X-Dup", " 2\t", []byte(`{"UserName":"u"}`))
	f.Add("GET", "/things/v1/", "HTTP/1.0", "Host", "peer", []byte{})
	f.Add("PATCH", "/things/v1/", "", "Host", "peer", []byte("{}"))
	f.Add("GET", "/things/v1/", "HTTP/1.1", "X-Auth-Token", "s\x01ecret", []byte{})
	f.Add("GET", "/things/v1/", "HTTP/1.1", "X-Auth-Token", "\U00028ae8\x03", []byte{})
	for _, bad := range [][5]string{
		{"GE T", "/x", "HTTP/1.1", "Host", "peer"}, {"", "/x", "HTTP/1.1", "Host", "peer"},
		{"GET", "", "HTTP/1.1", "Host", "peer"}, {"GET", "/a b", "HTTP/1.1", "Host", "peer"},
		{"GET", "/a\x7f", "HTTP/1.1", "Host", "peer"}, {"GET", "/x", "HTTP/2.0", "Host", "peer"},
		{"GET", "/x", "HTTP/1.1", "Ho st", "peer"}, {"GET", "/x", "HTTP/1.1", "Host", "b\rmc"},
		{"GET", "/x", "HTTP/1.1", "X:Y", "v"},
		{"GET", "/x", "HTTP/1.1", "Transfer-Encoding", "chunked"}, {"GET", "/x", "HTTP/1.1", "content-length", "9"},
		{"GET", "/x", "HTTP/1.1", "X", strings.Repeat("v", maxLine)},
	} {
		f.Add(bad[0], bad[1], bad[2], bad[3], bad[4], []byte("ab"))
	}
	f.Fuzz(func(t *testing.T, method, target, proto, name, value string, body []byte) {
		length := strconv.Itoa(len(body))
		r := &Request{Method: method, Target: target, Proto: proto,
			Headers: []Header{{Name: name, Value: value}, {Name: "Content-Length", Value: length}}}
		var head bytes.Buffer
		err := WriteRequestHead(&head, r)
		if proto == "" {
			proto = "HTTP/1.1"
		}
		requestLine, headerLine := method+" "+target+" "+proto, name+": "+value
		valid := token(method) && target != "" && !strings.ContainsAny(target, " \t") && proto == "HTTP/1.1" && token(name) &&
			!strings.ContainsFunc(requestLine+headerLine, control)
		if !valid {
			if !errors.Is(err, ErrInvalid) || head.Len() != 0 {
				t.Fatalf("WriteRequestHead(%q, %q): %v, wrote %q; want ErrInvalid and nothing", requestLine, headerLine, err,
					head.String())
			}
			// The error may say where a control byte is, but must not depend on the other bytes of the value.
			mask := []byte(value)
			for i, b := range mask {
				if !control(rune(b)) {
					mask[i] = 'v'
				}
			}
			masked := string(mask)
			r.Headers[0].Value = masked
			if again := WriteRequestHead(io.Discard, r); again == nil || again.Error() != err.Error() {
				t.Fatalf("the refusal %q depends on the value %q: with %q it is %v", err, value, masked, again)
			}
			return
		}
		want := requestLine + "\r\n" + headerLine + "\r\nContent-Length: " + length + "\r\n\r\n"
		if err != nil || head.String() != want {
			t.Fatalf("WriteRequestHead: %v, wrote %q; want %q", err, head.String(), want)
		}
		if strings.EqualFold(name, "Content-Length") || strings.EqualFold(name, "Transfer-Encoding") {
			return
		}
		o := readFrom(t, append(head.Bytes(), body...), 4096)
		if len(requestLine) > maxLine || len(headerLine) > maxLine {
			if !o.malformed {
				t.Fatalf("a line over %d bytes read back as %+v", maxLine, o)
			}
			return
		}
		wantReq := &IncomingRequest{Method: method, Target: target, Proto: proto, Headers: []Header{
			{Name: name, Value: strings.Trim(value, " \t"), Raw: headerLine},
			{Name: "Content-Length", Value: length, Raw: "Content-Length: " + length},
		}, Length: int64(len(body))}
		if !reflect.DeepEqual(o.req, wantReq) || o.bodyErr != nil || !bytes.Equal(o.body, body) || len(o.rest) != 0 {
			t.Fatalf("read back %+v with body %q (%v) then %q; want %+v with body %q", o.req, o.body, o.bodyErr, o.rest,
				wantReq, body)
		}
	})
}

func TestGet(t *testing.T) {
	hs := []Header{{Name: "Host", Value: "peer"}, {Name: "x-dup", Value: "first"}, {Name: "X-Dup", Value: "second"},
		{Name: "X-Empty", Value: ""}}
	for _, c := range []struct {
		name, want string
		ok         bool
	}{
		{"Host", "peer", true},
		{"HOST", "peer", true},
		{"X-Dup", "first", true},
		{"X-Empty", "", true},
		{"X-Absent", "", false},
		{"Hos", "", false},
		{"Host ", "", false},
		{"", "", false},
	} {
		if got, ok := Get(hs, c.name); got != c.want || ok != c.ok {
			t.Errorf("Get(%q) = %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
	if got, ok := Get(nil, "Host"); got != "" || ok {
		t.Errorf("Get of no headers = %q, %v", got, ok)
	}
}

func TestValues(t *testing.T) {
	hs := []Header{{Name: "Via", Value: "a"}, {Name: "X", Value: "x"}, {Name: "via", Value: "b"}, {Name: "VIA", Value: ""}}
	if got, want := Values(hs, "Via"), []string{"a", "b", ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("Values(Via) = %q, want %q", got, want)
	}
	if got := Values(hs, "Absent"); len(got) != 0 {
		t.Errorf("Values(Absent) = %q, want none", got)
	}
}

func FuzzGet(f *testing.F) {
	f.Add("Name", "name", "v")
	f.Add("a", "B", "")
	f.Fuzz(func(t *testing.T, name, asked, value string) {
		hs := []Header{{Name: "Other", Value: "o"}, {Name: name, Value: value}, {Name: name, Value: "again"}}
		var want []string
		for _, h := range hs {
			if strings.EqualFold(h.Name, asked) {
				want = append(want, h.Value)
			}
		}
		got, ok := Get(hs, asked)
		if ok != (len(want) > 0) || ok && got != want[0] {
			t.Fatalf("Get(%q) = %q, %v among %q", asked, got, ok, want)
		}
		if all := Values(hs, asked); !slices.Equal(all, want) {
			t.Fatalf("Values(%q) = %q, want %q", asked, all, want)
		}
	})
}

func TestCloses(t *testing.T) {
	conn := func(v string) []Header { return []Header{{Name: "connection", Value: v}} }
	for _, c := range []struct {
		name  string
		proto string
		hs    []Header
		want  bool
	}{
		{"1.1 with nothing", "HTTP/1.1", nil, false},
		{"1.1 close", "HTTP/1.1", conn("close"), true},
		{"1.1 close in a list, any case", "HTTP/1.1", conn("Keep-Alive, CLOSE"), true},
		{"1.1 on a second line", "HTTP/1.1", append(conn("keep-alive"), Header{Name: "Connection", Value: "close"}), true},
		{"1.1 a token that only holds close", "HTTP/1.1", conn("closed"), false},
		{"1.0 with nothing", "HTTP/1.0", nil, true},
		{"1.0 keep-alive", "HTTP/1.0", conn("keep-alive"), false},
		{"1.0 keep-alive then close", "HTTP/1.0", conn("keep-alive, close"), true},
	} {
		if got := Closes(c.proto, c.hs); got != c.want {
			t.Errorf("%s: Closes = %v, want %v", c.name, got, c.want)
		}
	}
}

// relayPlanted is a word that the peer sends. No error may quote it.
const relayPlanted = "QUOTED-BY-THE-PEER"

const chunkedAnswer = "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nContent-Type: application/json\r\n\r\n" +
	"7;ext=1\r\n{\"a\":1}\r\n3\r\n,\"b\r\n00a \r\n\":\"xyzwv\"}\r\n0\r\nX-Trailer: t\r\n\r\n"

// relayOne relays one response from br, and returns it with its decoded body.
func relayOne(t *testing.T, br *bufio.Reader, raw io.Writer, method string) (*Incoming, []byte) {
	t.Helper()
	in, err := RelayResponse(br, raw, method)
	if err != nil {
		t.Fatalf("RelayResponse: %v", err)
	}
	if in == nil || in.Head == nil || in.Body == nil {
		t.Fatalf("RelayResponse gave %+v", in)
	}
	body, err := io.ReadAll(in.Body)
	if err != nil {
		t.Fatalf("reading the body: %v", err)
	}
	return in, body
}

func TestRelayResponse(t *testing.T) {
	t.Run("a chunked answer with odd sizes, an extension and a trailer is copied byte for byte and decoded", func(t *testing.T) {
		next := "HTTP/1.1 204 No Content\r\n\r\n"
		br := bufio.NewReader(strings.NewReader(chunkedAnswer + next))
		var raw bytes.Buffer
		in, body := relayOne(t, br, &raw, "GET")
		if raw.String() != chunkedAnswer {
			t.Errorf("copied\n%q\nwant\n%q", raw.String(), chunkedAnswer)
		}
		if string(body) != `{"a":1},"b":"xyzwv"}` {
			t.Errorf("decoded %q", body)
		}
		if got := in.Trailers(); len(got) != 1 || got[0].Name != "X-Trailer" || got[0].Value != "t" {
			t.Errorf("trailers %+v", got)
		}
		raw.Reset()
		if in, _ := relayOne(t, br, &raw, "GET"); in.Head.Status != 204 || raw.String() != next {
			t.Errorf("the next answer on the connection: %d, %q", in.Head.Status, raw.String())
		}
	})
	t.Run("interim answers are kept and copied ahead of the final one", func(t *testing.T) {
		answer := "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 102 Processing\r\nX-A: 1\r\n\r\nHTTP/1.1 201 Created\r\n" +
			"Content-Length: 2\r\n\r\n{}"
		var raw bytes.Buffer
		in, body := relayOne(t, bufio.NewReader(strings.NewReader(answer)), &raw, "POST")
		if raw.String() != answer || string(body) != "{}" || in.Head.Status != 201 || len(in.Interim) != 2 ||
			in.Interim[0].Status != 100 || in.Interim[1].Status != 102 || len(in.Interim[1].Headers) != 1 {
			t.Errorf("relayed %+v, %q, copied %q", in, body, raw.String())
		}
	})
	t.Run("eight interim answers pass, a ninth is refused with nothing of it copied", func(t *testing.T) {
		eight := strings.Repeat("HTTP/1.1 102 Processing\r\n\r\n", 8)
		final := "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"
		var raw bytes.Buffer
		if in, _ := relayOne(t, bufio.NewReader(strings.NewReader(eight+final)), &raw, "GET"); len(in.Interim) != 8 ||
			raw.String() != eight+final {
			t.Errorf("eight interim answers: kept %d, copied %q", len(in.Interim), raw.String())
		}
		raw.Reset()
		_, err := RelayResponse(bufio.NewReader(strings.NewReader(eight+"HTTP/1.1 103 Early Hints\r\n\r\n"+final)), &raw, "GET")
		if !errors.Is(err, ErrMalformed) || raw.String() != eight {
			t.Errorf("a ninth: %v, copied %q; want ErrMalformed and the eight alone", err, raw.String())
		}
	})
	t.Run("an answer to HEAD has no body whatever its length says, and the next answer follows", func(t *testing.T) {
		head := "HTTP/1.1 200 OK\r\nContent-Length: 431\r\n\r\n"
		next := "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n"
		br := bufio.NewReader(strings.NewReader(head + next))
		var raw bytes.Buffer
		if _, body := relayOne(t, br, &raw, "HEAD"); len(body) != 0 || raw.String() != head {
			t.Errorf("decoded %q, copied %q", body, raw.String())
		}
		raw.Reset()
		if in, _ := relayOne(t, br, &raw, "GET"); in.Head.Status != 404 || raw.String() != next {
			t.Errorf("the next answer: copied %q", raw.String())
		}
	})
	t.Run("a body to the end of the stream is copied whole, and closes the connection", func(t *testing.T) {
		answer := "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\ndata: 1\n\ndata: 2\n\n"
		var raw bytes.Buffer
		in, body := relayOne(t, bufio.NewReader(strings.NewReader(answer)), &raw, "GET")
		if raw.String() != answer || string(body) != "data: 1\n\ndata: 2\n\n" || !in.Close {
			t.Errorf("copied %q, decoded %q, close %v", raw.String(), body, in.Close)
		}
	})
	for name, answer := range map[string]string{
		"a header line with no colon": "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n" + relayPlanted + "\r\n\r\nok",
		"a bad status line":           "HTTP/1.1 2000 " + relayPlanted + "\r\n\r\n",
		"two Content-Lengths": "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nContent-Length: 3\r\nX: " + relayPlanted +
			"\r\n\r\nok",
		"a coding other than chunked": "HTTP/1.1 200 OK\r\nTransfer-Encoding: gzip\r\nX: " + relayPlanted + "\r\n\r\n",
		"a head cut short":            "HTTP/1.1 200 OK\r\nX: " + relayPlanted,
		"an interim then a bad final": "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\n" + relayPlanted + "\r\n\r\n",
	} {
		t.Run("a head it cannot frame is refused, nothing of it copied: "+name, func(t *testing.T) {
			var raw bytes.Buffer
			in, err := RelayResponse(bufio.NewReader(strings.NewReader(answer)), &raw, "GET")
			if in != nil || err == nil {
				t.Fatalf("RelayResponse = %+v, %v; want nothing and an error", in, err)
			}
			if name != "a head cut short" && !errors.Is(err, ErrMalformed) {
				t.Errorf("error %v, want ErrMalformed", err)
			}
			if strings.Contains(err.Error(), relayPlanted) {
				t.Errorf("the refusal quotes the answer: %v", err)
			}
			interimOnly := name == "an interim then a bad final" && raw.String() == "HTTP/1.1 100 Continue\r\n\r\n"
			if raw.Len() != 0 && !interimOnly {
				t.Errorf("copied %q of a head it refused", raw.String())
			}
			good := "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"
			var again bytes.Buffer
			if _, body := relayOne(t, bufio.NewReader(strings.NewReader(good)), &again, "GET"); again.String() != good ||
				string(body) != "ok" {
				t.Errorf("a good answer after it: copied %q, decoded %q", again.String(), body)
			}
		})
	}
	t.Run("a bad chunk size copies the head alone, and the body read fails without quoting it", func(t *testing.T) {
		head := "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n"
		var raw bytes.Buffer
		in, err := RelayResponse(bufio.NewReader(strings.NewReader(head+"zz"+relayPlanted+"\r\nabc\r\n")), &raw, "GET")
		if err != nil {
			t.Fatalf("the head is good: %v", err)
		}
		_, err = io.ReadAll(in.Body)
		if !errors.Is(err, ErrMalformed) || strings.Contains(err.Error(), relayPlanted) {
			t.Errorf("reading the body: %v, want ErrMalformed without the bytes", err)
		}
		if raw.String() != head {
			t.Errorf("copied %q, want the head alone", raw.String())
		}
	})
}

// A header that was read keeps its exact line, until the caller changes its name or its value.
func TestHeaderThatWasRead(t *testing.T) {
	const line = "X-Auth-Token:\t secret  "
	for name, c := range map[string]struct {
		edit func(*Header)
		want string
	}{
		"unchanged":                    {func(*Header) {}, line},
		"a new value":                  {func(h *Header) { h.Value = "<redacted>" }, "X-Auth-Token: <redacted>"},
		"no value":                     {func(h *Header) { h.Value = "" }, "X-Auth-Token: "},
		"another name":                 {func(h *Header) { h.Name = "X-Other" }, "X-Other: secret"},
		"the name in other letters":    {func(h *Header) { h.Name = "x-auth-token" }, "x-auth-token: secret"},
		"a new value with a line feed": {func(h *Header) { h.Value = "a\nb" }, ""},
		"a name that is not a token":   {func(h *Header) { h.Name = "X Y" }, ""},
	} {
		r, err := ReadRequest(bufio.NewReader(strings.NewReader("GET / HTTP/1.1\r\n" + line + "\r\n\r\n")))
		if err != nil {
			t.Fatal(err)
		}
		c.edit(&r.Headers[0])
		var request, response bytes.Buffer
		errs := []error{WriteRequestHead(&request, &Request{Method: "GET", Target: "/", Headers: r.Headers}),
			WriteHead(&response, &Response{Status: 200, Reason: "OK", Headers: r.Headers})}
		wantRequest, wantResponse := "GET / HTTP/1.1\r\n"+c.want+"\r\n\r\n", "HTTP/1.1 200 OK\r\n"+c.want+"\r\n\r\n"
		if c.want == "" {
			wantRequest, wantResponse = "", ""
		}
		for _, err := range errs {
			if errors.Is(err, ErrInvalid) != (c.want == "") || err != nil && c.want != "" {
				t.Errorf("%s: %v", name, err)
			}
		}
		if request.String() != wantRequest || response.String() != wantResponse {
			t.Errorf("%s: wrote %q and %q, want %q and %q", name, &request, &response, wantRequest, wantResponse)
		}
	}
}

func TestWriteRequestHead(t *testing.T) {
	t.Run("the request line and exactly its header lines, raw where given, then the blank line", func(t *testing.T) {
		var b bytes.Buffer
		r := &Request{Method: "POST", Target: "/things/v1/UpdateService/upload?x=%2F", Proto: "HTTP/1.1", Headers: []Header{
			{Name: "Host", Value: "peer.example"}, {Name: "x-dup", Value: "1"}, {Name: "X-Dup", Value: "2"},
			{Name: "X-Spaced", Value: "padded", Raw: "X-Spaced:   padded  "}, {Name: "X-Obs", Value: "caf\xe9"},
			{Name: "Content-Length", Value: "5"}}, Body: []byte("never")}
		if err := WriteRequestHead(&b, r); err != nil {
			t.Fatal(err)
		}
		want := "POST /things/v1/UpdateService/upload?x=%2F HTTP/1.1\r\nHost: peer.example\r\nx-dup: 1\r\nX-Dup: 2\r\n" +
			"X-Spaced:   padded  \r\nX-Obs: caf\xe9\r\nContent-Length: 5\r\n\r\n"
		if b.String() != want {
			t.Errorf("wrote\n%q\nwant\n%q", b.String(), want)
		}
	})
	t.Run("an empty protocol is HTTP/1.1", func(t *testing.T) {
		var b bytes.Buffer
		err := WriteRequestHead(&b, &Request{Method: "GET", Target: "/things/v1/"})
		if want := "GET /things/v1/ HTTP/1.1\r\n\r\n"; err != nil || b.String() != want {
			t.Fatalf("WriteRequestHead: %v, wrote %q; want %q", err, b.String(), want)
		}
	})
	const secret = "SECRET-9f2c"
	for name, edit := range map[string]func(*Request){
		"a method that is not a token":         func(r *Request) { r.Method = "GE T" },
		"an empty target":                      func(r *Request) { r.Target = "" },
		"a target holding a space":             func(r *Request) { r.Target = "/things/v1/a b" + secret },
		"a target holding DEL":                 func(r *Request) { r.Target = "/things/v1/a\x7f" + secret },
		"a target holding a tab":               func(r *Request) { r.Target = "/things/v1/a\t" + secret },
		"another protocol":                     func(r *Request) { r.Proto = "HTTP/2.0" },
		"HTTP/1.0":                             func(r *Request) { r.Proto = "HTTP/1.0" },
		"a header name not a token":            func(r *Request) { r.Headers[0].Name = "Ho st" },
		"a header value holding CR":            func(r *Request) { r.Headers[0].Value = secret + "\r" },
		"a raw line holding LF":                func(r *Request) { r.Headers[0] = Header{Raw: "X-Auth-Token: " + secret + "\n"} },
		"a raw line with no colon":             func(r *Request) { r.Headers[0] = Header{Raw: "X-Auth-Token " + secret} },
		"a raw line whose name is not a token": func(r *Request) { r.Headers[0] = Header{Raw: "X-Auth-Token : " + secret} },
	} {
		t.Run("refused as the caller's mistake, writing and quoting nothing: "+name, func(t *testing.T) {
			r := &Request{Method: "GET", Target: "/things/v1/", Headers: []Header{{Name: "X-Auth-Token", Value: secret}}}
			if err := WriteRequestHead(io.Discard, r); err != nil {
				t.Fatalf("the request before the edit: %v", err)
			}
			edit(r)
			var b bytes.Buffer
			err := WriteRequestHead(&b, r)
			if !errors.Is(err, ErrInvalid) || errors.Is(err, ErrMalformed) || b.Len() != 0 {
				t.Fatalf("WriteRequestHead: %v, wrote %q; want ErrInvalid, not ErrMalformed, and nothing", err, b.String())
			}
			if strings.Contains(err.Error(), secret) || !strings.HasPrefix(err.Error(), "wire: invalid message: request: ") {
				t.Fatalf("error %q quotes the request or does not begin as it should", err)
			}
		})
	}
}

// onlyReader returns at most n bytes from each Read, so that a test can split the stream anywhere.
type onlyReader struct {
	r io.Reader
	n int
}

func (o *onlyReader) Read(p []byte) (int, error) {
	if len(p) > o.n {
		p = p[:o.n]
	}
	return o.r.Read(p)
}

func FuzzRelayResponse(f *testing.F) {
	f.Add([]byte(chunkedAnswer), "GET", 3)
	f.Add([]byte("HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}"), "POST", 1)
	f.Add([]byte("HTTP/1.1 200 OK\r\nContent-Length: 431\r\n\r\n"), "HEAD", 7)
	f.Add([]byte("HTTP/1.1 200 OK\r\n\r\nto the end"), "GET", 2)
	f.Add([]byte("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\nX-A: 1\r\nno colon\r\n\r\n"), "GET", 3)
	f.Add([]byte(strings.Repeat("HTTP/1.1 100 Continue\r\n\r\n", 9)+plainOK), "GET", 6)
	f.Add([]byte("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nzz"+relayPlanted+"\r\n"), "GET", 5)
	f.Add([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n"+relayPlanted+"\r\n\r\nok"), "GET", 4)
	f.Fuzz(func(t *testing.T, data []byte, method string, split int) {
		if split < 1 || split > 1<<16 {
			split = 1
		}
		relay := func(n int) ([]byte, []byte, error) {
			var raw bytes.Buffer
			in, err := RelayResponse(bufio.NewReader(&onlyReader{bytes.NewReader(data), n}), &raw, method)
			var body []byte
			if err == nil {
				body, err = io.ReadAll(in.Body)
			}
			return raw.Bytes(), body, err
		}
		raw, body, err := relay(split)
		if string(data) == chunkedAnswer && method == "GET" && (err != nil || len(body) == 0) {
			t.Fatalf("the chunked seed: %v", err)
		}
		if !bytes.HasPrefix(data, raw) {
			t.Fatalf("copied bytes the peer did not send:\n%q", raw)
		}
		if err != nil && bytes.Contains(data, []byte(relayPlanted)) && strings.Contains(err.Error(), relayPlanted) {
			t.Fatalf("the refusal quotes the answer: %v", err)
		}
		if len(body) > len(raw) {
			t.Fatalf("decoded %d bytes from %d copied", len(body), len(raw))
		}
		whole, wholeBody, wholeErr := relay(1 << 16)
		if !bytes.Equal(raw, whole) || !bytes.Equal(body, wholeBody) || (err == nil) != (wholeErr == nil) {
			t.Fatalf("reads of %d bytes relayed %q (%v), whole reads %q (%v)", split, raw, err, whole, wholeErr)
		}
	})
}

// parseRaw reads one response from raw, with its whole body.
func parseRaw(raw string) (*Response, []byte, error) {
	in, err := readResponse(bufio.NewReader(strings.NewReader(raw)), io.Discard, "GET")
	if err != nil {
		return nil, nil, err
	}
	body, err := io.ReadAll(in.Body)
	return in.Head, body, err
}

func TestReadResponse(t *testing.T) {
	t.Run("keeps header order, case, duplicates and raw lines, and the body's bytes", func(t *testing.T) {
		body := "{ \"Reading\" :1152921504606846977 }\r\n\xff\x00"
		raw := "HTTP/1.1 200 OK\r\nAllow: GET\r\nallow: PATCH\r\nETag: \"x\"\r\nServer:\t y \r\n" +
			"Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body
		r, got, err := parseRaw(raw)
		if err != nil {
			t.Fatal(err)
		}
		want := &Response{Status: 200, Reason: "OK", Headers: []Header{
			{Name: "Allow", Value: "GET", Raw: "Allow: GET"},
			{Name: "allow", Value: "PATCH", Raw: "allow: PATCH"},
			{Name: "ETag", Value: `"x"`, Raw: `ETag: "x"`},
			{Name: "Server", Value: "y", Raw: "Server:\t y "},
			{Name: "Content-Length", Value: strconv.Itoa(len(body)), Raw: "Content-Length: " + strconv.Itoa(len(body))},
		}}
		if !reflect.DeepEqual(r, want) || string(got) != body {
			t.Fatalf("response =\n%+v with body %q\nwant\n%+v with %q", r, got, want, body)
		}
	})

	t.Run("Content-Length frames each body, so responses read in turn", func(t *testing.T) {
		br := bufio.NewReader(strings.NewReader("HTTP/1.1 200 OK\r\nContent-Length: 3\r\n\r\nabc" +
			"HTTP/1.1 404 Not Found Here\r\nContent-Length: 0\r\n\r\n" +
			"HTTP/1.0 503 Service Unavailable\r\nContent-Length: 2\r\n\r\nxy"))
		for _, w := range []struct {
			status       int
			reason, body string
		}{{200, "OK", "abc"}, {404, "Not Found Here", ""}, {503, "Service Unavailable", "xy"}} {
			in, err := readResponse(br, io.Discard, "GET")
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(in.Body)
			if err != nil || in.Head.Status != w.status || in.Head.Reason != w.reason || string(body) != w.body {
				t.Fatalf("readResponse = %+v with body %q, %v; want %d %q with body %q", in.Head, body, err, w.status,
					w.reason, w.body)
			}
		}
	})

	t.Run("without Content-Length the body runs to the end of the stream, which closes the connection", func(t *testing.T) {
		raw := "HTTP/1.1 200 OK\r\nAllow: GET\r\n\r\nabc\r\n\r\nHTTP/1.1 200 OK\r\n"
		in, err := readResponse(bufio.NewReader(strings.NewReader(raw)), io.Discard, "GET")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(in.Body)
		if err != nil || string(body) != "abc\r\n\r\nHTTP/1.1 200 OK\r\n" || !in.Close {
			t.Fatalf("body %q, %v, close %v; want the rest of the stream as the body and the connection closed", body, err,
				in.Close)
		}
	})

	t.Run("204 and 304 have no body, whatever Content-Length says", func(t *testing.T) {
		for _, status := range []string{"204 No Content", "304 Not Modified"} {
			br := bufio.NewReader(strings.NewReader("HTTP/1.1 " + status + "\r\nContent-Length: 5\r\n\r\n" +
				"HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"))
			in, err := readResponse(br, io.Discard, "GET")
			if err != nil {
				t.Fatal(err)
			}
			if body, err := io.ReadAll(in.Body); err != nil || len(body) != 0 {
				t.Fatalf("%s: body %q, %v; want none", status, body, err)
			}
			next, err := readResponse(br, io.Discard, "GET")
			if err != nil {
				t.Fatal(err)
			}
			if body, err := io.ReadAll(next.Body); err != nil || string(body) != "ok" {
				t.Fatalf("%s: the next response's body %q, %v; want it read whole", status, body, err)
			}
		}
	})

	t.Run("reads past up to 8 interim responses", func(t *testing.T) {
		interim := "HTTP/1.1 100 Continue\r\n\r\n" + "HTTP/1.1 103 Early Hints\r\nLink: </x>\r\n\r\n" +
			strings.Repeat("HTTP/1.1 102 Processing\r\n\r\n", 5) + "HTTP/1.1 103 Early Hints\r\nLink: x\r\n\r\n"
		r, body, err := parseRaw(interim + plainOK)
		want := &Response{Status: 200, Reason: "OK", Headers: []Header{{Name: "Content-Length", Value: "2",
			Raw: "Content-Length: 2"}}}
		if err != nil || !reflect.DeepEqual(r, want) || string(body) != "{}" {
			t.Fatalf("readResponse = %+v with body %q, %v; want the final answer alone", r, body, err)
		}
		if _, _, err := parseRaw(interim + "HTTP/1.1 100 Continue\r\n\r\n" + plainOK); !errors.Is(err, ErrMalformed) {
			t.Fatalf("a ninth interim response: %v, want ErrMalformed", err)
		}
	})

	t.Run("says whether the peer closes the connection after the answer", func(t *testing.T) {
		for head, closes := range map[string]bool{
			"HTTP/1.1 200 OK":                                                false,
			"HTTP/1.1 200 OK\r\nConnection: close":                           true,
			"HTTP/1.1 200 OK\r\nConnection: Close":                           true,
			"HTTP/1.1 200 OK\r\nConnection: keep-alive, close":               true,
			"HTTP/1.1 200 OK\r\nconnection: x-trace,  CLOSE ":                true,
			"HTTP/1.1 200 OK\r\nConnection: x-trace\r\nConnection: close":    true,
			"HTTP/1.1 200 OK\r\nConnection: closed":                          false,
			"HTTP/1.1 200 OK\r\nX-Connection: close":                         false,
			"HTTP/1.0 200 OK":                                                true,
			"HTTP/1.0 200 OK\r\nConnection: keep-alive":                      false,
			"HTTP/1.0 200 OK\r\nConnection: Keep-Alive, x-trace":             false,
			"HTTP/1.0 200 OK\r\nConnection: keep-alive\r\nConnection: close": true,
			// With both headers, nobody can be sure where the body ends and the next answer begins.
			"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked": true,
		} {
			in, err := readResponse(bufio.NewReader(strings.NewReader(head+"\r\nContent-Length: 0\r\n\r\n")), io.Discard, "GET")
			if err != nil || in.Close != closes {
				t.Errorf("%q: close %v (%v), want %v", head, in != nil && in.Close, err, closes)
			}
		}
	})

	t.Run("decodes a chunked body, and keeps its trailers apart from the headers", func(t *testing.T) {
		br := bufio.NewReader(strings.NewReader("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nETag: \"x\"\r\n\r\n" +
			"4;name=value\r\n{\"a\"\r\nA\r\n:115292150\r\n2\r\n}\n\r\n0\r\nX-Checksum: 9\r\nx-checksum: 10\r\n\r\n" +
			plainOK))
		in, err := readResponse(br, io.Discard, "GET")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(in.Body)
		if err != nil {
			t.Fatal(err)
		}
		want := &Response{Status: 200, Reason: "OK", Headers: []Header{
			{Name: "Transfer-Encoding", Value: "chunked", Raw: "Transfer-Encoding: chunked"},
			{Name: "ETag", Value: `"x"`, Raw: `ETag: "x"`},
		}}
		trailers := []Header{{Name: "X-Checksum", Value: "9", Raw: "X-Checksum: 9"},
			{Name: "x-checksum", Value: "10", Raw: "x-checksum: 10"}}
		if !reflect.DeepEqual(in.Head, want) || !reflect.DeepEqual(in.Trailers(), trailers) ||
			string(body) != "{\"a\":115292150}\n" || in.Close {
			t.Fatalf("response =\n%+v with body %q, trailers %+v, close %v\nwant\n%+v with trailers %+v", in.Head, body,
				in.Trailers(), in.Close, want, trailers)
		}
		next, err := readResponse(br, io.Discard, "GET")
		if err != nil {
			t.Fatal(err)
		}
		if body, err := io.ReadAll(next.Body); err != nil || string(body) != "{}" {
			t.Fatalf("the next response's body %q, %v; want it read whole", body, err)
		}
	})

	t.Run("a chunked body read past its end stays ended, and the stream after it is left", func(t *testing.T) {
		br := bufio.NewReader(strings.NewReader("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n\r\n" +
			plainOK))
		in, err := readResponse(br, io.Discard, "GET")
		if err != nil {
			t.Fatal(err)
		}
		if body, err := io.ReadAll(in.Body); err != nil || string(body) != "{}" {
			t.Fatalf("body %q, %v", body, err)
		}
		if n, err := in.Body.Read(make([]byte, 8)); n != 0 || err != io.EOF {
			t.Fatalf("a read past the end = %d, %v; want 0, io.EOF", n, err)
		}
		next, err := readResponse(br, io.Discard, "GET")
		if err != nil || next.Head.Status != 200 {
			t.Fatalf("the next response = %+v, %v; want it whole", next, err)
		}
	})

	t.Run("trailers have the limit of a head, and do not count for the head's", func(t *testing.T) {
		answer := func(trailers int) string {
			return "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n" + strings.Repeat("X-H: v\r\n", maxHeaders-1) +
				"\r\n2\r\n{}\r\n0\r\n" + strings.Repeat("X-T: v\r\n", trailers) + "\r\n"
		}
		if r, _, err := parseRaw(answer(maxHeaders)); err != nil || len(r.Headers) != maxHeaders {
			t.Errorf("%d headers and as many trailers: %v, want them read", maxHeaders, err)
		}
		if _, _, err := parseRaw(answer(maxHeaders + 1)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%d trailers: %v, want ErrMalformed", maxHeaders+1, err)
		}
	})

	t.Run("trailers before a malformed one are kept", func(t *testing.T) {
		in, err := readResponse(bufio.NewReader(strings.NewReader("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n"+
			"2\r\n{}\r\n0\r\nX-A: 1\r\nX-B: 2\r\nbad line\r\n\r\n")), io.Discard, "GET")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(in.Body); !errors.Is(err, ErrMalformed) {
			t.Fatalf("reading the body: %v, want ErrMalformed", err)
		}
		want := []Header{{Name: "X-A", Value: "1", Raw: "X-A: 1"}, {Name: "X-B", Value: "2", Raw: "X-B: 2"}}
		if !reflect.DeepEqual(in.Trailers(), want) {
			t.Errorf("trailers %+v, want %+v", in.Trailers(), want)
		}
	})

	t.Run("refuses a malformed response with ErrMalformed, naming the response and quoting none of it", func(t *testing.T) {
		const s = "SECRET-9f2c"
		const chunked = "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n"
		for name, raw := range map[string]string{
			"a four-digit status":              "HTTP/1.1 2000 " + s + "\r\nContent-Length: 0\r\n\r\n",
			"a status that is not digits":      "HTTP/1.1 abc " + s + "\r\nContent-Length: 0\r\n\r\n",
			"another protocol":                 "HTTP/2 200 " + s + "\r\nContent-Length: 0\r\n\r\n",
			"a header with no colon":           "HTTP/1.1 200 OK\r\nX-Auth-Token " + s + "\r\nContent-Length: 0\r\n\r\n",
			"a space before the colon":         "HTTP/1.1 200 OK\r\nX-Auth-Token : " + s + "\r\nContent-Length: 0\r\n\r\n",
			"a control byte in a value":        "HTTP/1.1 200 OK\r\nSet-Cookie: " + s + "\x01b\r\nContent-Length: 0\r\n\r\n",
			"a line ending in a bare LF":       "HTTP/1.1 200 OK\nX: " + s + "\r\n\r\n",
			"a negative Content-Length":        "HTTP/1.1 200 OK\r\nContent-Length: -1" + s + "\r\n\r\n",
			"conflicting Content-Lengths":      "HTTP/1.1 200 OK\r\nContent-Length: 3\r\nContent-Length: 4\r\n\r\nabcd",
			"an unsupported Transfer-Encoding": "HTTP/1.1 200 OK\r\nTransfer-Encoding: " + s + "\r\n\r\n",
			"two Transfer-Encodings":           chunked + "Transfer-Encoding: chunked\r\n\r\n0\r\n\r\n",
			"a chunk size that is not hex":     chunked + "\r\n" + s + "\r\nab\r\n0\r\n\r\n",
			"a chunk longer than its size":     chunked + "\r\n2\r\nab" + s + "\r\n0\r\n\r\n",
			"a chunk ending in CR alone":       "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nab\rX0\r\n\r\n",
			"a trailer with no colon":          "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\nX " + s + "\r\n\r\n",
			"a line over 64 KiB":               "HTTP/1.1 200 " + s + strings.Repeat("a", maxLine) + "\r\n\r\n",
			"a chunk size past 63 bits":        chunked + "\r\n8000000000000000\r\nab\r\n0\r\n\r\n" + s,
		} {
			_, _, err := parseRaw(raw)
			if !errors.Is(err, ErrMalformed) {
				t.Errorf("%s: error %v, want ErrMalformed", name, err)
				continue
			}
			msg := err.Error()
			if strings.Contains(msg, s) || strings.Contains(msg, "\\x") ||
				!strings.HasPrefix(msg, ErrMalformed.Error()+" response: ") {
				t.Errorf("%s: error %q quotes the response or does not begin as it should", name, msg)
			}
		}
	})

	t.Run("an answer that breaks after its status line keeps the head as far as it was read", func(t *testing.T) {
		token := Header{Name: "X-Auth-Token", Value: "t", Raw: "X-Auth-Token: t"}
		location := Header{Name: "Location", Value: "/s/1", Raw: "Location: /s/1"}
		for raw, want := range map[string]*Response{
			"HTTP/1.1 201 Created\r\nX-Auth-Token: t\r\nSet-Cookie : x\r\n\r\n": {Status: 201, Reason: "Created",
				Headers: []Header{token}},
			"HTTP/1.1 201 Created\r\nX-Auth-Token: t\r\nTransfer-Encoding: gzip\r\n\r\n": {Status: 201, Reason: "Created",
				Headers: []Header{token, {Name: "Transfer-Encoding", Value: "gzip", Raw: "Transfer-Encoding: gzip"}}},
			"HTTP/1.1 201 Created\r\nX-Auth-Token: t\r\nLocation: /s/1\r\n": {Status: 201, Reason: "Created",
				Headers: []Header{token, location}},
			"HTTP/1.1 201 Created\r\nX-Auth-Token: t\r\nLocation: /s": {Status: 201, Reason: "Created", Headers: []Header{token}},
			"HTTP/1.1 100 Continue\r\nX : y\r\n\r\n" + plainOK:        {Status: 100, Reason: "Continue"},
		} {
			in, err := readResponse(bufio.NewReader(strings.NewReader(raw)), io.Discard, "GET")
			if err == nil || in == nil || in.Body != nil || !reflect.DeepEqual(in.Head, want) {
				t.Errorf("%q: readResponse = %+v, %v; want the head %+v, no body and the error", raw, in, err, want)
			}
		}
	})

	t.Run("an answer without a status line has no head, and says so if its first line is another", func(t *testing.T) {
		for raw, other := range map[string]bool{
			"HTTP/1.1 2000 OK\r\n\r\n": true,
			"}\n":                      true,
			"HTTP/1.1 20":              false,
			"":                         false,
			"HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 2000 OK\r\n\r\n": false,
			"HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 20":              false,
			strings.Repeat("HTTP/1.1 100 Continue\r\n\r\n", 9):      false,
			"HTTP/1.1 200 OK\r\nbad line\r\n\r\n":                   false,
		} {
			in, err := readResponse(bufio.NewReader(strings.NewReader(raw)), io.Discard, "GET")
			if err == nil || errors.Is(err, errNoStatusLine) != other {
				t.Errorf("%q: %v, want an error, and errNoStatusLine %v", raw, err, other)
			}
			if headless := !strings.HasPrefix(raw, "HTTP/1.1 200 OK"); headless && in.Head != nil {
				t.Errorf("%q: head %+v, want none", raw, in.Head)
			}
		}
	})

	t.Run("status 101 is the last answer, and what follows it is not read", func(t *testing.T) {
		br := bufio.NewReader(strings.NewReader("HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: x\r\nContent-Length: 4\r\n\r\nrest"))
		in, err := readResponse(br, io.Discard, "GET")
		if err != nil || in.Head.Status != 101 || len(in.Interim) != 1 || !in.Close {
			t.Fatalf("readResponse = %+v, %v; want the 101 after one interim answer, and the connection closed", in, err)
		}
		if body, err := io.ReadAll(in.Body); err != nil || len(body) != 0 || br.Buffered() != 4 {
			t.Fatalf("body %q, %v, and %d bytes left; want no body, and 4 bytes left", body, err, br.Buffered())
		}
	})

	t.Run("a head of 1 MiB past its status line is read, and one byte more refused", func(t *testing.T) {
		status := "HTTP/1.1 200 " + strings.Repeat("r", maxLine-13)
		// fill returns header lines of n bytes in all, with the CRLF of each.
		fill := func(n int) string {
			var b strings.Builder
			line := func(i, cost int) {
				name := fmt.Sprintf("X-%03d: ", i)
				b.WriteString(name + strings.Repeat("v", cost-2-len(name)) + "\r\n")
			}
			const most = 1 << 15
			i := 0
			for ; n > 2*most; n -= most {
				line(i, most)
				i++
			}
			line(i, n/2)
			line(i+1, n-n/2)
			return b.String()
		}
		budget := maxHead - len(status)
		if _, _, err := parseRaw(status + "\r\n" + fill(budget) + "\r\n"); err != nil {
			t.Fatalf("a head at the budget: %v", err)
		}
		if _, _, err := parseRaw(status + "\r\n" + fill(budget+1) + "\r\n"); !errors.Is(err, ErrMalformed) {
			t.Fatalf("a head a byte over the budget: %v, want ErrMalformed", err)
		}
	})

	t.Run("a chunk size may carry spaces and tabs around it", func(t *testing.T) {
		r, body, err := parseRaw("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n 5 \r\nabcde\r\n\t0\t\r\n\r\n")
		if err != nil || r.Status != 200 || string(body) != "abcde" {
			t.Fatalf("readResponse = %+v with body %q, %v; want the five bytes", r, body, err)
		}
	})

	t.Run("a stream cut short is io.ErrUnexpectedEOF, not malformed", func(t *testing.T) {
		for name, raw := range map[string]string{
			"in the head":                  "HTTP/1.1 200 OK\r\nAllow",
			"in the body":                  "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nabc",
			"before the body's first byte": "HTTP/1.1 200 OK\r\nContent-Length: 3\r\n\r\n",
			"in a chunk":                   "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nabc",
			"before a chunk's first byte":  "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\n",
			"before a chunk's terminator":  "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc",
			"inside a chunk's terminator":  "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r",
			"before the last chunk":        "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n",
			"in the trailers":              "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\nX: y\r\n",
			"after an interim response":    "HTTP/1.1 100 Continue\r\n\r\n",
		} {
			if _, _, err := parseRaw(raw); !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, ErrMalformed) {
				t.Errorf("%s: error %v, want io.ErrUnexpectedEOF", name, err)
			}
		}
	})

}

type responseOutcome struct {
	resp, partial         *Response
	trailers              []Header
	body, rest            []byte
	close                 bool
	eof, malformed, short bool
}

func readResponseFrom(t *testing.T, data []byte, size int, method string) responseOutcome {
	br := bufio.NewReaderSize(bytes.NewReader(data), size)
	in, err := readResponse(br, io.Discard, method)
	var partial *Response
	if err != nil {
		if in.Body != nil {
			t.Fatalf("readResponse(%q) failed with a body to read: %v", data, err)
		}
		partial = in.Head
	}
	var body []byte
	if err == nil {
		body, err = io.ReadAll(in.Body)
	}
	o := responseOutcome{eof: err == io.EOF, malformed: errors.Is(err, ErrMalformed), short: errors.Is(err, io.ErrUnexpectedEOF)}
	if err != nil && !o.eof && !o.malformed && !o.short {
		t.Fatalf("readResponse(%q): %v, which is neither ErrMalformed nor a cut-short stream", data, err)
	}
	o.partial = partial
	if err == nil {
		o.resp, o.trailers, o.body, o.close = in.Head, in.Trailers(), body, in.Close
		o.rest, _ = io.ReadAll(br)
	}
	return o
}

// cutLine returns the first line of data without its CRLF, and what comes after it.
func cutLine(data []byte) (string, []byte, bool) {
	line, after, ok := bytes.Cut(data, []byte("\r\n"))
	return string(line), after, ok
}

// counted counts the bytes that were read from it.
type counted struct {
	r io.Reader
	n int
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func FuzzReadResponse(f *testing.F) {
	for _, in := range []string{
		plainOK,
		"HTTP/1.1 200 OK\r\nAllow: GET\r\nallow: PATCH\r\nServer:\t y \r\nContent-Length: 4\r\n\r\n" +
			"\xff\x00\r\nHTTP/1.1 200 OK\r\n",
		"HTTP/1.1 404 Not Found Here\r\nContent-Length: 0\r\n\r\n" + plainOK,
		"HTTP/1.1 200 OK\r\nAllow: GET\r\n\r\nabc\r\n\r\nHTTP/1.1 200 OK\r\n",
		"HTTP/1.1 204 No Content\r\nContent-Length: 5\r\n\r\n" + plainOK,
		"HTTP/1.1 304 Not Modified\r\nContent-Length: 5\r\n\r\n",
		"HTTP/1.1 101 Switching\r\n\r\nrest",
		"HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 103 Early\r\nLink: </x>\r\n\r\n" + plainOK,
		strings.Repeat("HTTP/1.1 100 Continue\r\n\r\n", 9) + plainOK,
		"HTTP/1.0 200 OK\r\nConnection: keep-alive, x\r\nContent-Length: 2\r\n\r\n{}",
		"HTTP/1.1 200 OK\r\nConnection: x, close\r\nContent-Length: 2\r\n\r\n{}",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nETag: \"x\"\r\n\r\n" +
			"4;name=value\r\n{\"a\"\r\nA\r\n:115292150\r\n2\r\n}\n\r\n0\r\nX-Checksum: 9\r\nx-checksum: 10\r\n\r\n" + plainOK,
		"HTTP/1.1 200 OK\r\ntransfer-encoding: chunked\r\nContent-Length: 3\r\n\r\n0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\nX-A: 1\r\nbad line\r\n\r\n",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n" + strings.Repeat("X: y\r\n", maxHeaders-1) +
			"\r\n0\r\nX-A: 1\r\nX-B: 2\r\n\r\n",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n" + strings.Repeat("X: y\r\n", maxHeaders+1) + "\r\n",
		"HTTP/1.1 20 OK\r\nContent-Length: 0\r\n\r\n",
		"HTTP/2 200 OK\r\nContent-Length: 0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nBad Name: x\r\nContent-Length: 0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nX-A: a\x01b\r\nContent-Length: 0\r\n\r\n",
		"HTTP/1.1 200 OK\nContent-Length: 0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nContent-Length: -1\r\n\r\n",
		"HTTP/1.1 200 OK\r\nContent-Length: 3\r\nContent-Length: 4\r\n\r\nabcd",
		"HTTP/1.1 200 OK\r\nContent-Length: 99999999999999999\r\n\r\nabc",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n7fffffff\r\nab",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nabc\r\n0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n-1\r\nab\r\n0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nConnection: close\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nab\r\n0\r\n\r\n",
		"HTTP/1.1 200 OK\r\n X-Folded: y\r\nX-N: a\x00b\r\nContent-Length: 0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n1\r\na\r\n1\r\nb\r\n1\r\nc\r\n0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: gzip\r\n\r\n\x1f\x8b",
		"HTTP/1.1 200 OK\r\nAllow",
		"HTTP/1.1 200 OK\r\n" + strings.Repeat("X: y\r\n", maxHeaders+1) + "\r\n",
		"HTTP/1.1 200 " + strings.Repeat("a", maxLine) + "\r\n\r\n",
		"HTTP/1.1 503 Service Unavailable\r\nContent-Length: 40\r\n\r\n" + plainOK,
		"",
	} {
		for _, max := range []uint16{0, 1, 2, 3, 1024} {
			f.Add([]byte(in), max, false)
			f.Add([]byte(in), max, true)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte, max uint16, head bool) {
		method := "GET"
		if head {
			method = "HEAD"
		}
		o := readResponseFrom(t, data, 4096, method)
		if small := readResponseFrom(t, data, 16, method); !reflect.DeepEqual(o, small) {
			t.Fatalf("a 16-byte buffer reads %+v, a 4 KiB one %+v", small, o)
		}
		if o.eof != (len(data) == 0) {
			t.Fatalf("io.EOF is %v for %q", o.eof, data)
		}
		if p := o.partial; p != nil {
			after := string(data)
			for _, h := range p.Headers {
				i := strings.Index(after, "\r\n"+h.Raw+"\r\n")
				if i < 0 || p.Status < 100 || p.Status > 999 {
					t.Fatalf("the head %+v kept from %q is not as the stream gave it", p, data)
				}
				after = after[i+2+len(h.Raw):]
			}
		}
		if o.resp == nil {
			return
		}
		resp, after := o.resp, data
		var status string
		for interim := 0; ; interim++ {
			status, after, _ = cutLine(after)
			code, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(status, "HTTP/1.1 "), "HTTP/1.0 "), " ")
			if !strings.HasPrefix(code, "1") || len(code) != 3 || code == "101" {
				break
			}
			if interim == 8 {
				t.Fatalf("read past %d interim responses: %q", interim+1, data)
			}
			for {
				var line string
				line, after, _ = cutLine(after)
				if line == "" {
					break
				}
			}
		}
		code := strconv.Itoa(resp.Status)
		proto, rest, _ := strings.Cut(status, " ")
		if proto != "HTTP/1.0" && proto != "HTTP/1.1" || resp.Status < 200 && resp.Status != 101 || resp.Status > 999 ||
			rest != code+" "+resp.Reason && (resp.Reason != "" || rest != code) || strings.ContainsFunc(status, control) {
			t.Fatalf("status line %q read as %d %q", status, resp.Status, resp.Reason)
		}
		inHead, size := 0, len(status)
		var lengths, codings []string
		keepAlive, closeToken := false, false
		for {
			line, next, ok := cutLine(after)
			if !ok {
				t.Fatalf("accepted a head with no blank line: %q", data)
			}
			after = next
			if line == "" {
				break
			}
			if inHead == len(resp.Headers) || resp.Headers[inHead].Raw != line {
				t.Fatalf("headers %+v are not the head's lines in order, from %q", resp.Headers, line)
			}
			h := resp.Headers[inHead]
			name, value, _ := strings.Cut(line, ":")
			if name != h.Name || !token(name) || strings.Trim(value, " \t") != h.Value ||
				strings.ContainsFunc(line, control) || len(line) > maxLine {
				t.Fatalf("header %+v", h)
			}
			switch {
			case strings.EqualFold(name, "Transfer-Encoding"):
				codings = append(codings, h.Value)
			case strings.EqualFold(name, "Content-Length"):
				lengths = append(lengths, h.Value)
			case strings.EqualFold(name, "Connection"):
				for _, tok := range strings.Split(h.Value, ",") {
					tok = strings.Trim(tok, " \t")
					keepAlive = keepAlive || strings.EqualFold(tok, "keep-alive")
					closeToken = closeToken || strings.EqualFold(tok, "close")
				}
			}
			inHead++
			size += len(line) + 2
		}
		if inHead > maxHeaders || size > maxHead {
			t.Fatalf("a head of %d headers and %d bytes accepted", inHead, size)
		}
		if inHead != len(resp.Headers) {
			t.Fatalf("headers %+v are more than the %d of the head", resp.Headers, inHead)
		}
		trailers := o.trailers
		bodyAt := len(data) - len(after)
		var body []byte
		var ends []int // for each byte of the body, the offset in data after it
		toEnd := false
		switch {
		case head || resp.Status == 101 || resp.Status == 204 || resp.Status == 304:
			body = []byte{}
		case len(codings) == 1 && strings.EqualFold(codings[0], "chunked"):
			body, after, trailers, ends = unchunk(t, data, after, trailers)
		case codings != nil:
			t.Fatalf("Transfer-Encoding %q accepted", codings)
		case lengths != nil:
			n, err := strconv.ParseUint(lengths[0], 10, 63)
			if err != nil || n > uint64(len(after)) || slices.ContainsFunc(lengths, func(v string) bool {
				m, err := strconv.ParseUint(v, 10, 63)
				return err != nil || m != n
			}) {
				t.Fatalf("Content-Length %q framed a body of the %d bytes left", lengths, len(after))
			}
			body, after = after[:n], after[n:]
		default:
			body, after, toEnd = after, nil, true
		}
		if ends == nil {
			for i := range body {
				ends = append(ends, bodyAt+i+1)
			}
		}
		if len(trailers) > 0 || !bytes.Equal(o.body, body) || !bytes.Equal(o.rest, after) {
			t.Fatalf("body %q, trailers %+v, then %q; want %q, then %q", o.body, trailers, o.rest, body, after)
		}
		framedTwice, last := codings != nil && lengths != nil, resp.Status == 101
		if closes := proto == "HTTP/1.0" && !keepAlive || closeToken || toEnd || framedTwice || last; o.close != closes {
			t.Fatalf("close %v for %q, want %v", o.close, data, closes)
		}

		// With a limit of max bytes, the reader returns the first max bytes and an error if there are more. From the stream it
		// reads at most one byte more than that, and what fits in the buffer.
		src := &counted{r: bytes.NewReader(data)}
		in, err := readResponse(bufio.NewReaderSize(src, 16), io.Discard, method)
		if err != nil {
			t.Fatalf("a second read of %q: %v", data, err)
		}
		kept, err := io.ReadAll(&capped{r: in.Body, most: int64(max)})
		want := body[:min(len(body), int(max))]
		over := errors.Is(err, bounded.ErrTooLong)
		if !bytes.Equal(kept, want) || over != (len(body) > int(max)) || err != nil && !over {
			t.Fatalf("under a cap of %d: kept %q, %v; want %q, over %v", max, kept, err, want, len(body) > int(max))
		}
		need := len(data) - len(after)
		if len(body) > int(max) {
			need = ends[max]
		}
		if src.n > need+16 {
			t.Fatalf("under a cap of %d, read %d bytes of %q, want at most %d", max, src.n, data, need+16)
		}
	})
}

// unchunk decodes the chunked body at the start of after, and compares the lines after it with trailers. It returns the body, the
// bytes that follow, the trailers for which there was no line, and for each byte of the body the offset in data after it.
func unchunk(t *testing.T, data, after []byte, trailers []Header) ([]byte, []byte, []Header, []int) {
	t.Helper()
	body := []byte{}
	var ends []int
	for {
		line, next, ok := cutLine(after)
		sizeField, _, _ := strings.Cut(line, ";")
		n, err := strconv.ParseUint(strings.Trim(sizeField, " \t"), 16, 63)
		if !ok || err != nil || strings.ContainsFunc(line, control) {
			t.Fatalf("accepted the chunk size line %q in %q", line, data)
		}
		if n == 0 {
			after = next
			break
		}
		if uint64(len(next)) < n+2 || string(next[n:n+2]) != "\r\n" {
			t.Fatalf("accepted a chunk of %d bytes that does not end in CRLF, in %q", n, data)
		}
		at := len(data) - len(next)
		for i := range int(n) {
			ends = append(ends, at+i+1)
		}
		body = append(body, next[:n]...)
		after = next[n+2:]
	}
	for {
		line, next, ok := cutLine(after)
		if !ok {
			t.Fatalf("accepted trailers with no blank line: %q", data)
		}
		after = next
		if line == "" {
			return body, after, trailers, ends
		}
		if len(trailers) == 0 || trailers[0].Raw != line {
			t.Fatalf("trailer line %q, want %+v", line, trailers)
		}
		name, value, _ := strings.Cut(line, ":")
		if name != trailers[0].Name || !token(name) || strings.Trim(value, " \t") != trailers[0].Value {
			t.Fatalf("trailer %+v", trailers[0])
		}
		trailers = trailers[1:]
	}
}
