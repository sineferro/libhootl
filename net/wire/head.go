// SPDX-License-Identifier: BSD-3-Clause

package wire

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// ErrMalformed is wrapped by every error about a message that the peer sent. A server can answer those with status 400, while
// other errors mean that the connection failed.
//
// The text of such an error begins with the text of ErrMalformed, and names the broken rule. It never quotes the message, which
// may contain a password. A program may store the text, and recognize it later by its beginning, which will not change.
var ErrMalformed = errors.New("wire: malformed")

// ErrInvalid is wrapped by every error about a message that the caller wants to send. Nothing of the message was sent. For the
// text of such an error, the same holds as with ErrMalformed: it begins with the text of ErrInvalid.
var ErrInvalid = errors.New("wire: invalid message")

// ErrTransferEncoding is wrapped, as well as ErrMalformed, by the error of ReadRequest for a request with Transfer-Encoding, such
// as a chunked one. The request may be valid, but this package does not read its body. A server can answer it with status 411.
var ErrTransferEncoding = errors.New("wire: request with Transfer-Encoding")

// malformedError is an ErrMalformed. If kind is not nil, it is that error too.
type malformedError struct {
	what, rule string
	kind       error
}

func (e *malformedError) Error() string { return ErrMalformed.Error() + " " + e.what + ": " + e.rule }

func (e *malformedError) Is(target error) bool { return target == ErrMalformed || target == e.kind }

const (
	maxLine    = 64 << 10
	maxHead    = 1 << 20
	maxHeaders = 256
	maxInterim = 8 // the most 1xx responses before the final one
)

func malformed(format string, a ...any) error {
	return &malformedError{what: "message", rule: fmt.Sprintf(format, a...)}
}

func invalid(what, format string, a ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrInvalid, what, fmt.Sprintf(format, a...))
}

// within adds to a malformedError which kind of message it was, request or response.
func within(what string, err error) error {
	var m *malformedError
	if errors.As(err, &m) {
		m.what = what
	}
	return err
}

// Header is one header line. To send one, set Name and Value.
//
// A header that was read also has Raw, the exact line without its CRLF. If the header is sent on unchanged, exactly this line is
// written. If the caller has changed Name or Value, Raw no longer fits them, and the new name and value are written instead.
//
// To send a line that is broken on purpose, set Raw and leave Name empty.
type Header struct {
	Name, Value string // Value has no spaces or tabs around it
	Raw         string
}

// line returns the line to write, and whether it is Raw.
func (h Header) line() (line string, raw bool) {
	if h.Raw != "" {
		name, value, ok := strings.Cut(h.Raw, ":")
		if h.Name == "" || ok && name == h.Name && trim(value) == h.Value {
			return h.Raw, true
		}
	}
	return h.Name + ": " + h.Value, false
}

// trim removes the spaces and tabs around the value of a header.
func trim(value string) string { return strings.Trim(value, " \t") }

// Request is a request to send.
type Request struct {
	Method, Target string // Target is sent exactly as given
	Proto          string // empty or HTTP/1.1, which mean the same; nothing else can be sent
	Headers        []Header
	Body           []byte
	// Timeout, if not zero, replaces Client.Timeout for this request.
	Timeout time.Duration
	// Resend allows Client.Do to send a request with any method twice if a kept connection fails: see Client.Do. Set it only if
	// it does no harm when the server acts on the request twice.
	Resend bool
}

// IncomingRequest is a request that ReadRequest has read.
type IncomingRequest struct {
	Method, Target, Proto string // Target is exactly as sent, not decoded or cleaned
	Headers               []Header
	// Length is the length of the body. It is -1 if the request has no Content-Length, and then there is no body.
	Length int64
	// Body ends where the body does. Read it to its end before the next ReadRequest on the same connection.
	Body io.Reader
}

// Response is an HTTP/1.1 response.
type Response struct {
	Status  int
	Reason  string
	Headers []Header
	Body    []byte
}

// ReadRequest reads the head of the next request. Its Body then reads from br.
//
// The error is io.EOF only if the stream ends before the first byte of a request. If the request line is good but a later line is
// malformed, ReadRequest returns the part that it has read together with the error, so that a server can log it. It does the same
// with ErrTransferEncoding.
func ReadRequest(br *bufio.Reader) (*IncomingRequest, error) {
	req, err := readRequest(br)
	return req, within("request", err)
}

func readRequest(br *bufio.Reader) (*IncomingRequest, error) {
	line, err := readLine(br, true)
	if err != nil {
		return nil, err
	}
	req, err := parseRequestLine(line)
	if err != nil {
		return nil, err
	}
	req.Headers, err = readFields(br, maxHead-len(line))
	if errors.Is(err, ErrMalformed) {
		return req, err
	}
	if err != nil {
		return nil, err
	}
	return req, req.frame(br)
}

// readFields reads header lines up to the blank line, at most maxHeaders of them. With an error, it returns those that it has
// read. budget is how many bytes the head may still have.
func readFields(br *bufio.Reader, budget int) ([]Header, error) {
	var fields []Header
	for {
		line, err := readLine(br, false)
		if err != nil {
			return fields, err
		}
		if line == "" {
			return fields, nil
		}
		if budget -= len(line) + 2; budget < 0 || len(fields) == maxHeaders {
			return fields, malformed("head over %d bytes or %d headers", maxHead, maxHeaders)
		}
		h, err := parseHeader(line)
		if err != nil {
			return fields, err
		}
		fields = append(fields, h)
	}
}

// readLine reads one line that ends in CRLF. If first is set, the stream may end before the line, which gives io.EOF.
func readLine(br *bufio.Reader, first bool) (string, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > maxLine+2 {
			return "", malformed("line over %d bytes", maxLine)
		}
		switch err {
		case nil:
			if len(buf) < 2 || buf[len(buf)-2] != '\r' {
				return "", malformed("line ends in a bare LF")
			}
			line := buf[:len(buf)-2]
			if i := bytes.IndexFunc(line, isCtl); i >= 0 {
				return "", malformed("control byte at %d in a line of %d bytes", i, len(line))
			}
			return string(line), nil
		case bufio.ErrBufferFull:
		case io.EOF:
			if first && len(buf) == 0 {
				return "", io.EOF
			}
			return "", io.ErrUnexpectedEOF
		default:
			return "", err
		}
	}
}

// isCtl reports whether r is a control character other than tab, which no line may contain. Bytes above 0x7f are allowed,
// although they are obsolete: devices send them, and a proxy has to pass them on.
func isCtl(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }

// Writable reports whether WriteHead can write this header: the name is a valid header name, and the value has no control
// character other than tab.
func Writable(name, value string) bool {
	return isToken(name) && strings.IndexFunc(value, isCtl) < 0
}

// isToken reports whether s is a token by RFC 9110, as methods and header names must be.
func isToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0 {
			continue
		}
		return false
	}
	return true
}

func parseRequestLine(line string) (*IncomingRequest, error) {
	parts := strings.Split(line, " ")
	if len(parts) != 3 || !isToken(parts[0]) || parts[1] == "" || strings.ContainsRune(parts[1], '\t') ||
		(parts[2] != "HTTP/1.1" && parts[2] != "HTTP/1.0") {
		return nil, malformed("request line of %d bytes is not METHOD TARGET HTTP/1.x", len(line))
	}
	return &IncomingRequest{Method: parts[0], Target: parts[1], Proto: parts[2]}, nil
}

func parseHeader(line string) (Header, error) {
	name, value, ok := strings.Cut(line, ":")
	if !ok || !isToken(name) {
		return Header{}, malformed("header line of %d bytes is not a token name, a colon and a value", len(line))
	}
	return Header{Name: name, Value: trim(value), Raw: line}, nil
}

// WriteHead writes the status line, the headers of r and the blank line. It adds nothing and ignores r.Body, so the caller can
// write the body afterwards.
//
// WriteHead writes nothing and returns an error that wraps ErrInvalid if a line has a control character other than tab, or if the
// name of a header is not valid.
//
// Everything else is written as it is, so that a test server can answer like a broken device: a Status such as 7 or 99999, and a
// Header with only a Raw line that is no header.
func WriteHead(w io.Writer, r *Response) error {
	b, err := responseHead(r)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// WriteResponse writes the same as WriteHead, and then r.Body.
func WriteResponse(w io.Writer, r *Response) error {
	b, err := responseHead(r)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, r.Body...))
	return err
}

func responseHead(r *Response) ([]byte, error) {
	return encodeHead("response", fmt.Sprintf("HTTP/1.1 %d %s", r.Status, r.Reason), r.Headers)
}

// WriteRequestHead writes the request line, the headers of r and the blank line. It adds nothing and ignores r.Body, so the
// caller can write the body afterwards.
//
// WriteRequestHead writes nothing and returns an error that wraps ErrInvalid if the method, the target or a header is not valid.
// Unlike WriteHead, it refuses a Raw line that is no header.
func WriteRequestHead(w io.Writer, r *Request) error {
	b, err := requestHead(r)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

func requestHead(r *Request) ([]byte, error) {
	if !isToken(r.Method) || r.Target == "" || strings.ContainsAny(r.Target, " \t") || r.Proto != "" && r.Proto != "HTTP/1.1" {
		return nil, invalid("request", "request line is not METHOD TARGET HTTP/1.1")
	}
	for i, h := range r.Headers {
		line, raw := h.line()
		if name, _, ok := strings.Cut(line, ":"); raw && (!ok || !isToken(name)) {
			return nil, invalid("request", "raw header %d is not a token name, a colon and a value", i+1)
		}
	}
	return encodeHead("request", r.Method+" "+r.Target+" HTTP/1.1", r.Headers)
}

// encodeHead returns the bytes of a head: its first line, the headers and the blank line. what is the kind of message, for the
// errors.
func encodeHead(what, first string, hs []Header) ([]byte, error) {
	if i := strings.IndexFunc(first, isCtl); i >= 0 {
		return nil, invalid(what, "control byte at %d in the first line", i)
	}
	for i, h := range hs {
		line, raw := h.line()
		if !raw && !isToken(h.Name) {
			return nil, invalid(what, "header %d has a name that is not a token", i+1)
		}
		if at := strings.IndexFunc(line, isCtl); at >= 0 {
			return nil, invalid(what, "control byte at %d in header %d", at, i+1)
		}
	}
	return appendHeaders([]byte(first+"\r\n"), hs), nil
}

// appendHeaders appends the lines of hs and the blank line to b.
func appendHeaders(b []byte, hs []Header) []byte {
	for _, h := range hs {
		line, _ := h.line()
		b = append(append(b, line...), "\r\n"...)
	}
	return append(b, "\r\n"...)
}

func parseStatusLine(line string) (*Response, string, error) {
	proto, rest, _ := strings.Cut(line, " ")
	code, reason, _ := strings.Cut(rest, " ")
	status, err := strconv.Atoi(code)
	if proto != "HTTP/1.1" && proto != "HTTP/1.0" || err != nil || len(code) != 3 || status < 100 {
		return nil, "", malformed("status line of %d bytes is not HTTP/1.x, three digits and a reason", len(line))
	}
	return &Response{Status: status, Reason: reason}, proto, nil
}

// Closes reports whether the peer closes the connection after a response with these headers. It does so if a Connection header
// has "close", and with HTTP/1.0 unless one has "keep-alive".
func Closes(proto string, headers []Header) bool {
	keepAlive := false
	for _, line := range Values(headers, "Connection") {
		for _, token := range strings.Split(line, ",") {
			switch token = strings.Trim(token, " \t"); {
			case strings.EqualFold(token, "close"):
				return true
			case strings.EqualFold(token, "keep-alive"):
				keepAlive = true
			}
		}
	}
	return proto == "HTTP/1.0" && !keepAlive
}

// Get returns the value of the first header called name, and whether there is one. Upper and lower case are the same. If a header
// may come more than once and that matters, use Values.
func Get(hs []Header, name string) (string, bool) {
	for _, h := range hs {
		if strings.EqualFold(h.Name, name) {
			return h.Value, true
		}
	}
	return "", false
}

// Values returns the values of all headers called name, in the order they were sent. Upper and lower case are the same.
func Values(hs []Header, name string) []string {
	var out []string
	for _, h := range hs {
		if strings.EqualFold(h.Name, name) {
			out = append(out, h.Value)
		}
	}
	return out
}

// Incoming is a response that RelayResponse is reading.
type Incoming struct {
	Interim []*Response // the 1xx answers that came first, other than 101
	Head    *Response   // the final answer, without its body
	// Body is the decoded body. Reading it also copies the raw bytes, with their chunk sizes, to the writer that RelayResponse
	// got.
	Body io.Reader
	// Close says that the peer closes the connection after this response.
	Close bool

	chunked *chunked // the Body, if it is chunked
}

// Trailers returns the headers that came after a chunked body. Read Body to its end first. If a trailer is malformed, Trailers
// returns those before it.
func (in *Incoming) Trailers() []Header {
	if in.chunked == nil {
		return nil
	}
	return in.chunked.trailers
}

// RelayResponse reads the response to a request from br and copies its bytes to raw exactly as they came. The method is the one
// of the request. Pass io.Discard if nobody needs the copy.
//
// RelayResponse itself reads the heads, interim ones too. It copies a head only when it has read all of it and knows where the
// body ends. The body follows as the caller reads Incoming.Body. Chunk sizes and trailers are copied only as whole lines.
//
// If a head is refused, nothing of it is copied, and the error wraps ErrMalformed. If the stream ends too early, the error is
// io.EOF before the first byte of the response, and io.ErrUnexpectedEOF after it.
func RelayResponse(br *bufio.Reader, raw io.Writer, method string) (*Incoming, error) {
	in, err := readResponse(br, raw, method)
	if err != nil {
		return nil, err
	}
	return in, nil
}

// errNoStatusLine is the kind of an ErrMalformed for a response whose first line is no status line. A Client then takes what it
// has read for the rest of an earlier answer.
var errNoStatusLine = errors.New("wire: no status line")

// readResponse is RelayResponse, except that with an error it returns what it has read: the interim responses, and as Head the
// part of the head that it was reading. Head is nil if there was no status line, and Body is nil.
func readResponse(br *bufio.Reader, raw io.Writer, method string) (*Incoming, error) {
	in := &Incoming{}
	for {
		first := len(in.Interim) == 0
		in.Head = nil
		line, err := readLine(br, first)
		var proto string
		if err == nil {
			in.Head, proto, err = parseStatusLine(line)
		}
		if err != nil {
			if m, ok := errors.AsType[*malformedError](err); ok && first {
				m.kind = errNoStatusLine
			}
			return in, within("response", err)
		}
		if in.Head.Headers, err = readFields(br, maxHead-len(line)); err != nil {
			return in, within("response", err)
		}
		final := in.Head.Status >= 200 || in.Head.Status == 101
		switch {
		case final:
			err = in.frame(br, raw, proto, method)
		case len(in.Interim) == maxInterim:
			in.Head, err = nil, malformed("more than %d interim responses", maxInterim)
		}
		if err != nil {
			return in, within("response", err)
		}
		if _, err := raw.Write(appendHeaders([]byte(line+"\r\n"), in.Head.Headers)); err != nil {
			in.Body = nil
			return in, err
		}
		if final {
			return in, nil
		}
		in.Interim = append(in.Interim, in.Head)
	}
}
