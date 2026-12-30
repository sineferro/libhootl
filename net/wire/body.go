// SPDX-License-Identifier: BSD-3-Clause

package wire

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/files/bounded"
)

// frame finds out where the body of r ends.
func (r *IncomingRequest) frame(br *bufio.Reader) error {
	if _, coded := Get(r.Headers, "Transfer-Encoding"); coded {
		return &malformedError{rule: "Transfer-Encoding requests are not supported", kind: ErrTransferEncoding}
	}
	n, err := contentLength(r.Headers)
	if err != nil {
		return err
	}
	r.Length, r.Body = n, &bodyReader{br: br, left: max(n, 0)}
	return nil
}

func parseLength(s string) (int64, error) {
	n, err := strconv.ParseUint(s, 10, 63) // unlike ParseInt, it refuses a sign
	if err != nil {
		return 0, malformed("Content-Length of %d bytes is not a decimal length", len(s))
	}
	return int64(n), nil
}

type bodyReader struct {
	br   *bufio.Reader
	left int64
}

func (b *bodyReader) Read(p []byte) (int, error) {
	if b.left == 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.br.Read(p)
	b.left -= int64(n)
	if err == io.EOF && b.left > 0 {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// frame finds out where the body ends. The raw bytes of the body are copied to raw as they are read.
func (in *Incoming) frame(br *bufio.Reader, raw io.Writer, proto, method string) error {
	hs := in.Head.Headers
	codings := Values(hs, "Transfer-Encoding")
	_, length := Get(hs, "Content-Length")
	// With both headers, the peer may see the end of the body elsewhere, so read nothing after it.
	in.Close = Closes(proto, hs) || length && len(codings) > 0 || in.Head.Status == 101
	if method == "HEAD" || in.Head.Status == 101 || in.Head.Status == 204 || in.Head.Status == 304 {
		in.Body = bytes.NewReader(nil)
		return nil
	}
	n, err := contentLength(hs)
	switch {
	case len(codings) > 1 || len(codings) == 1 && !strings.EqualFold(codings[0], "chunked"):
		return malformed("Transfer-Encoding other than chunked alone")
	case len(codings) == 1:
		in.chunked = &chunked{br: br, raw: raw}
		in.Body = in.chunked
	case err != nil:
		return err
	case n < 0:
		in.Body, in.Close = io.TeeReader(br, raw), true
	default:
		in.Body = io.TeeReader(&bodyReader{br: br, left: n}, raw)
	}
	return nil
}

// contentLength returns the value of Content-Length, or -1 if there is none. If there are several, they must be equal.
func contentLength(headers []Header) (int64, error) {
	n := int64(-1)
	for _, line := range Values(headers, "Content-Length") {
		v, err := parseLength(line)
		if err != nil {
			return 0, err
		}
		if n >= 0 && v != n {
			return 0, malformed("conflicting Content-Length headers")
		}
		n = v
	}
	return n, nil
}

// chunked decodes a chunked body as it is read. Once it has ended or failed, it returns the same error again.
type chunked struct {
	br       *bufio.Reader
	raw      io.Writer // gets every byte that was read, with the chunk sizes
	trailers []Header
	left     int64 // bytes of the current chunk that were not read yet
	inChunk  bool  // inside a chunk, so the CRLF after its data is still to come
	err      error
}

func (c *chunked) Read(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	if c.left == 0 {
		if c.err = c.next(); c.err != nil {
			return 0, c.err
		}
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.br.Read(p)
	c.left -= int64(n)
	if err = c.emit(p[:n], unexpected(err)); err != nil {
		c.err = err
	}
	return n, c.err
}

// emit copies b to raw. It returns err, or the error of the copy if that fails.
func (c *chunked) emit(b []byte, err error) error {
	if len(b) > 0 {
		if _, werr := c.raw.Write(b); werr != nil {
			return werr
		}
	}
	return err
}

// next reads the end of the current chunk and the size of the next one. After the last chunk it reads the trailers and returns
// io.EOF.
func (c *chunked) next() error {
	if c.inChunk {
		var end [2]byte
		if _, err := io.ReadFull(c.br, end[:]); err != nil {
			return unexpected(err)
		}
		if string(end[:]) != "\r\n" {
			return within("response", malformed("chunk longer than its size"))
		}
		if err := c.emit(end[:], nil); err != nil {
			return err
		}
	}
	line, err := readLine(c.br, false)
	if err != nil {
		return within("response", err)
	}
	size, _, _ := strings.Cut(line, ";")
	n, err := strconv.ParseUint(strings.Trim(size, " \t"), 16, 63)
	if err != nil {
		return within("response", malformed("chunk size line of %d bytes is not hex", len(line)))
	}
	if err := c.emit([]byte(line+"\r\n"), nil); err != nil {
		return err
	}
	if n > 0 {
		c.left, c.inChunk = int64(n), true
		return nil
	}
	if c.trailers, err = readFields(c.br, maxHead); err != nil {
		return within("response", err)
	}
	return c.emit(appendHeaders(nil, c.trailers), io.EOF)
}

func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// capped reads a body of at most most bytes. If there are more, it fails with bounded.ErrTooLong. Once it has ended or failed, it
// returns the same error again and does not read r.
type capped struct {
	r          io.Reader
	most, read int64
	err        error
}

func (c *capped) Read(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	left := c.most - c.read
	if left == 0 {
		var one [1]byte
		if _, c.err = io.ReadFull(c.r, one[:]); c.err == nil {
			c.err = fmt.Errorf("wire: the body is %w: the limit is %d bytes", bounded.ErrTooLong, c.most)
		}
		return 0, c.err
	}
	n, err := c.r.Read(p[:min(int64(len(p)), left)])
	c.read, c.err = c.read+int64(n), err
	return n, err
}
