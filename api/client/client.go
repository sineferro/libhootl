// SPDX-License-Identifier: BSD-3-Clause

// Package client asks an operator API, as package operator makes them. It is for the client package of a program: that has the
// paths and the types of its API, and one short method for each call, on Get, Post, Changes and Do.
//
// Each request has the token as it is then, a limit of time, and a limit on the bytes of its answer. A redirect is not followed,
// as it would take the token to where it says, and no proxy of the environment is used.
//
// An API may say more in a later release. So members that the types do not have are passed over, and a Refusal may have a word
// that the caller does not know.
//
// No error quotes an answer. A Refusal has the texts of one in its fields, and only its status and its word in its Error.
package client

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/duration"
	"github.com/sineferro/libhootl/files/bounded"
)

const (
	usualLimit  = 10 * time.Second
	usualAnswer = 16 << 20 // bytes

	// keptOpen is how many connections stay open between requests, as a caller may send as many acts side by side.
	keptOpen = 16
	// keptFor is shorter than the 30 s after which httpserver closes a connection without a request. An act that is sent just
	// then fails, and net/http does not send it again.
	keptFor = 20 * time.Second
)

var (
	// ErrAddress is an address in none of the forms of Config.Address. It does not quote the address, which may have a login.
	ErrAddress = errors.New("client: an address is unix:/path, http://host:port or https://host:port")
	// ErrPlain is a Config.TLS for an address that is not https.
	ErrPlain = errors.New("client: TLS is for an address that is https")
	// ErrNoAnswer means that there was no answer, or not all of one. If the server was reached, it may have done the call. If the
	// time was up, or the context of the caller ended, the error wraps the error of the context too.
	ErrNoAnswer = errors.New("no answer")
	// ErrNotAPI means that what answered is not the API that the caller expects.
	ErrNotAPI = errors.New("the answer is not one of the API")

	errPath = errors.New("the path of a call starts with a slash")
)

// Config says where an API is and how to ask it. Only Address is required.
type Config struct {
	// Address is unix:/path, http://host:port or https://host:port, as endpoint.Ready has it.
	Address string
	// Token returns the token as it is now. It is called for each request, from several goroutines. nil or "" sends none.
	Token func() string
	// TLS is for an https address. nil trusts what the system trusts.
	TLS *tls.Config
	// MaxAnswer is the most bytes that an answer may have, 0 for 16 MiB.
	MaxAnswer int64
	// Clock measures the limits of time. nil is the real clock.
	Clock clock.Clock
}

// Client asks one API. It is safe for concurrent use.
type Client struct {
	config    Config
	base      string
	transport *http.Transport
}

// Dial makes a client. It does not connect yet.
func Dial(c Config) (*Client, error) {
	base, socket, err := parse(c.Address)
	if err != nil {
		return nil, err
	}
	if c.TLS != nil && !strings.HasPrefix(base, "https:") {
		return nil, ErrPlain
	}
	c.MaxAnswer = cmp.Or(c.MaxAnswer, usualAnswer)
	t := &http.Transport{TLSClientConfig: c.TLS.Clone(), MaxIdleConnsPerHost: keptOpen, IdleConnTimeout: keptFor}
	if socket != "" {
		t.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		}
	}
	return &Client{c, base, t}, nil
}

func parse(address string) (base, socket string, err error) {
	if path, is := strings.CutPrefix(address, "unix:"); is {
		if !filepath.IsAbs(path) {
			return "", "", ErrAddress
		}
		return "http://localhost", path, nil
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" ||
		*u != (url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}) || strings.Trim(u.Path, "/") != "" {
		return "", "", ErrAddress
	}
	return u.Scheme + "://" + u.Host, "", nil
}

// Close closes the connections that no request uses.
func (c *Client) Close() { c.transport.CloseIdleConnections() }

// Call is one request.
type Call struct {
	Method, Path string // the path starts with a slash, such as /v0/status
	Query        url.Values
	Body         any // is sent as JSON, nil for none
	// Limit is the most time that the call may take, 0 for 10 seconds. It counts only if the context has no deadline. A context
	// of clock.WithTimeout tells none, so there the limit is on top of the caller's and the shorter of the two counts: a call
	// that may take longer than 10 seconds has to set Limit.
	Limit time.Duration
	// Token is sent in place of that of the Config, for a call that is made for somebody who may do less.
	Token string
}

// Do makes a call, and reads its answer as JSON into answer. With nil the answer is not looked at.
//
// The error names the method and the path. It wraps a *Refusal if the API refused, and ErrNoAnswer, ErrNotAPI or
// bounded.ErrTooLong if there is no answer to read.
func (c *Client) Do(ctx context.Context, call Call, answer any) error {
	if err := c.do(ctx, call, answer); err != nil {
		return fmt.Errorf("%s %s: %w", call.Method, call.Path, err)
	}
	return nil
}

// Get reads something. query may be nil.
func Get[T any](ctx context.Context, c *Client, path string, query url.Values) (answer T, err error) {
	return answer, c.Do(ctx, Call{Method: http.MethodGet, Path: path, Query: query}, &answer)
}

// Post does something that is answered. body may be nil.
func Post[T any](ctx context.Context, c *Client, path string, body any) (answer T, err error) {
	return answer, c.Do(ctx, Call{Method: http.MethodPost, Path: path, Body: body}, &answer)
}

// Changes asks for the events after a number, from a call that operator.Changes made. T is the form of the answer, such as an
// eventlog.Changes. If there are none, the API waits for as long as wait says, which may be a minute at most. The limit of the
// call is as much longer.
func Changes[T any](ctx context.Context, c *Client, path string, after uint64, wait time.Duration) (answer T, err error) {
	query := url.Values{"after": {strconv.FormatUint(after, 10)}, "wait": {duration.Of(wait).String()}}
	return answer, c.Do(ctx, Call{Method: http.MethodGet, Path: path, Query: query, Limit: max(wait, 0) + usualLimit}, &answer)
}

func (c *Client) do(ctx context.Context, call Call, answer any) error {
	if !strings.HasPrefix(call.Path, "/") {
		return errPath // it would go on with the name of the host, and the token would go there
	}
	if _, has := ctx.Deadline(); !has {
		limited, cancel := clock.WithTimeout(ctx, c.config.Clock, cmp.Or(call.Limit, usualLimit))
		defer cancel()
		ctx = limited
	}
	var body io.Reader
	if call.Body != nil {
		b, err := json.Marshal(call.Body, json.Deterministic(true))
		if err != nil {
			return fmt.Errorf("the body cannot be written as JSON: %w", err)
		}
		body = bytes.NewReader(b)
	}
	at := c.base + call.Path
	if len(call.Query) > 0 {
		at += "?" + call.Query.Encode()
	}
	r, err := http.NewRequestWithContext(ctx, call.Method, at, body)
	if err != nil {
		return err // of the caller's own method and path
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	token := call.Token
	if token == "" && c.config.Token != nil {
		token = c.config.Token()
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	got, err := c.transport.RoundTrip(r) // an http.Client would follow redirects
	if err != nil {
		return unanswered(ctx, err)
	}
	defer got.Body.Close()
	text, err := bounded.Read(got.Body, c.config.MaxAnswer)
	switch {
	case errors.Is(err, bounded.ErrTooLong):
		return fmt.Errorf("the answer is %w", err)
	case err != nil:
		return unanswered(ctx, err)
	case got.StatusCode/100 != 2:
		return refusal(got.StatusCode, text)
	case answer != nil && json.Unmarshal(text, answer) != nil:
		return ErrNotAPI
	}
	return nil
}

// unanswered says why there is no answer. It leaves out the text of an err that may have words of the server's in it.
func unanswered(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ErrNoAnswer, ctx.Err())
	}
	if on, is := errors.AsType[*net.OpError](err); is && (on.Op == "dial" || on.Op == "remote error") { // an alert of TLS
		return fmt.Errorf("%w: %w", ErrNoAnswer, on.Err)
	}
	if of, is := errors.AsType[*tls.CertificateVerificationError](err); is {
		why := "nobody who is trusted signed it"
		if _, is := errors.AsType[x509.HostnameError](of.Err); is {
			why = "it is for another name"
		} else if no, is := errors.AsType[x509.CertificateInvalidError](of.Err); is && no.Reason == x509.Expired {
			why = "it has expired, or is not valid yet"
		}
		return fmt.Errorf("%w: the server's certificate is refused: %s", ErrNoAnswer, why)
	}
	return ErrNoAnswer
}

// Refusal is the answer to a call that the API did not do.
type Refusal struct {
	Status   int
	Reason   string // the fixed word, "" if the API gave none, as for a wrong token
	Detail   string // what is wrong, for a person. It may have names of what the API runs
	Expected uint64 // the number to go on with, if Reason is driven.OutOfStep

	body []byte
}

func (r *Refusal) Error() string {
	return strings.TrimSuffix(fmt.Sprintf("refused: %d %s", r.Status, r.Reason), " ")
}

// Read reads the JSON of the refusal, for members that only some APIs have.
func (r *Refusal) Read(into any) error {
	if json.Unmarshal(r.body, into) != nil {
		return ErrNotAPI
	}
	return nil
}

// word is the form of a reason. A text that has another is not shown in an error.
var word = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// refusal is the error for a status that is not one of success. A server's own failure is a refusal only if it says why: else it
// may be of a gateway, and the call may have been done.
func refusal(status int, body []byte) error {
	var says struct {
		Reason   string `json:"reason"`
		Detail   string `json:"detail"`
		Expected uint64 `json:"expected"`
	}
	if json.Unmarshal(body, &says) != nil || !word.MatchString(says.Reason) {
		says.Reason = ""
	}
	if status < 400 || status >= 500 && says.Reason == "" {
		return fmt.Errorf("%w: it has the status %d", ErrNotAPI, status)
	}
	return &Refusal{status, says.Reason, says.Detail, says.Expected, body}
}
