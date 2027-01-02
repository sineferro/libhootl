// SPDX-License-Identifier: BSD-3-Clause

// Package sentrytest is a Sentry for tests. It keeps the bytes of each request as they came, so that a test can compare the
// whole of it: what is sent to a Sentry is what package sentry allows, and nothing else.
package sentrytest

import (
	"bufio"
	"io"
	"net"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// maxRequest is the most bytes of a request that are read.
const maxRequest = 1 << 20

// Request is a request as it came.
type Request struct {
	Raw string // every byte of the headers and the body
	// Text is Raw with what differs from run to run replaced by a word in capitals, and lines that end with "\n".
	Text string
}

// Server is the fake Sentry.
type Server struct {
	Address string       // host and port
	Got     chan Request // a request is here before it is answered
}

// Text is the Text of a request to the DSN of the project 7 whose event is event: the members of its headers are these.
func Text(event string) string {
	return head + event + "\n"
}

const head = `POST /api/7/envelope/ HTTP/1.1
Host: HOST
User-Agent: sentry.go/SDK
Content-Length: N
Content-Type: application/x-sentry-envelope
X-Sentry-Auth: Sentry sentry_version=7, sentry_client=sentry.go/SDK, sentry_key=public
Connection: close

{"event_id":"ID","sent_at":"SENT","dsn":"http://public@HOST/7","sdk":{"name":"sentry.go","version":"SDK"}}
{"type":"event","length":N}
`

// DSN returns a DSN of the server. path ends with the project, and may have a prefix before it.
func (s *Server) DSN(path string) string { return "http://public@" + s.Address + "/" + path }

// Serve starts a server at a loopback address for the time of the test. answer is the whole response, "" for 200.
func Serve(t testing.TB, answer string) *Server {
	if answer == "" {
		answer = "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}"
	}
	return serve(t, answer)
}

// Silent starts a server that takes requests and never answers them.
func Silent(t testing.TB) *Server { return serve(t, "") }

func serve(t testing.TB, answer string) *Server {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	s := &Server{Address: l.Addr().String(), Got: make(chan Request, 64)}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				raw, err := read(c)
				if err != nil {
					t.Errorf("a request is not whole: %v", err)
					return
				}
				s.Got <- Request{Raw: raw, Text: s.normal(raw)}
				if answer == "" {
					_, _ = io.Copy(io.Discard, c) // until the sender gives up
					return
				}
				_, _ = io.WriteString(c, answer)
			}()
		}
	}()
	return s
}

// read reads the bytes of one request, whose length is said in its headers.
func read(c net.Conn) (string, error) {
	r := bufio.NewReader(io.LimitReader(c, maxRequest))
	var raw strings.Builder
	length := 0
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return "", err
		}
		raw.WriteString(line)
		if name, value, is := strings.Cut(line, ":"); is && strings.EqualFold(name, "Content-Length") {
			if length, err = strconv.Atoi(strings.TrimSpace(value)); err != nil {
				return "", err
			}
		}
		if line == "\r\n" {
			break
		}
	}
	_, err := io.CopyN(&raw, r, int64(length))
	return raw.String(), err
}

// The members whose values differ from run to run.
var vary = []struct {
	is   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`Content-Length: [0-9]+`), "Content-Length: N"},
	{regexp.MustCompile(`"event_id":"[0-9a-f]{32}"`), `"event_id":"ID"`},
	{regexp.MustCompile(`"sent_at":"[0-9T:.-]+Z"`), `"sent_at":"SENT"`},
	{regexp.MustCompile(`"length":[0-9]+`), `"length":N`},
	{regexp.MustCompile(`sentry\.go/[0-9.]+`), "sentry.go/SDK"},
	{regexp.MustCompile(`("name":"sentry\.go","version":)"[0-9.]+"`), `$1"SDK"`},
}

func (s *Server) normal(raw string) string {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.ReplaceAll(text, s.Address, "HOST")
	for _, v := range vary {
		text = v.is.ReplaceAllString(text, v.with)
	}
	for _, own := range [][2]string{{"go", runtime.Version()}, {"goarch", runtime.GOARCH}, {"goos", runtime.GOOS}} {
		text = strings.ReplaceAll(text, `"`+own[0]+`":"`+own[1]+`"`, `"`+own[0]+`":"`+strings.ToUpper(own[0])+`"`)
	}
	return text
}
