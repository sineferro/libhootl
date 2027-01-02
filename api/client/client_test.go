// SPDX-License-Identifier: BSD-3-Clause

package client

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/clocktest"
	"github.com/sineferro/libhootl/files/bounded"
	"github.com/sineferro/libhootl/testing/isolate"
)

func dial(t *testing.T, c Config) *Client {
	t.Helper()
	is, err := Dial(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(is.Close)
	return is
}

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := isolate.Server(t, h)
	s.Start()
	return s.URL
}

// says answers every request in the same way.
func says(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

type lamp struct {
	Room string `json:"room"`
}

func TestWhatIsSent(t *testing.T) {
	var got string
	c := dial(t, Config{Address: serve(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = strings.Join([]string{r.Method, r.URL.String(), r.Header.Get("Content-Type"), string(body)}, " ")
		io.WriteString(w, `{"room":"hall","shoeSize":44}`)
	})})
	for _, x := range []struct {
		name string
		do   func() (lamp, error)
		want string
	}{
		{"a read", func() (lamp, error) { return Get[lamp](t.Context(), c, "/v0/lamp", nil) }, "GET /v0/lamp  "},
		{"a read with a query", func() (lamp, error) {
			return Get[lamp](t.Context(), c, "/v0/lamp", map[string][]string{"room": {"a b"}})
		}, "GET /v0/lamp?room=a+b  "},
		{"an act", func() (lamp, error) { return Post[lamp](t.Context(), c, "/v0/lamp/on", lamp{"hall"}) },
			`POST /v0/lamp/on application/json {"room":"hall"}`},
		{"an act without a body", func() (lamp, error) { return Post[lamp](t.Context(), c, "/v0/off", nil) }, "POST /v0/off  "},
		{"changes", func() (lamp, error) { return Changes[lamp](t.Context(), c, "/v0/changes", 7, 0) },
			"GET /v0/changes?after=7&wait=0s  "},
		{"changes to wait for", func() (lamp, error) { return Changes[lamp](t.Context(), c, "/v0/changes", 7, time.Minute) },
			"GET /v0/changes?after=7&wait=1m  "},
	} {
		if answer, err := x.do(); err != nil || answer.Room != "hall" || got != x.want {
			t.Errorf("%s: %q, want %q; %+v, %v", x.name, got, x.want, answer, err)
		}
	}
}

func TestAPathWithNoSlashIsNotAsked(t *testing.T) {
	c := dial(t, Config{Address: "http://localhost:1", Token: func() string {
		t.Error("the token is on its way")
		return "secret"
	}})
	for _, path := range []string{"", "v0/lamp", "@127.0.0.1:2/v0/lamp", ".example/v0/lamp"} {
		if err := c.Do(t.Context(), Call{Method: http.MethodGet, Path: path}, nil); !errors.Is(err, errPath) {
			t.Errorf("%q: %v", path, err)
		}
	}
}

func TestAnAnswerThatNobodyReads(t *testing.T) {
	for _, body := range []string{"", "done"} {
		c := dial(t, Config{Address: serve(t, says(200, body))})
		if err := c.Do(t.Context(), Call{Method: "POST", Path: "/"}, nil); err != nil {
			t.Errorf("%q: %v", body, err)
		}
	}
}

func TestTheTokenIsAskedForEachTime(t *testing.T) {
	var got []string
	tokens := []string{"first", "second", ""}
	address := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
	})
	c := dial(t, Config{Address: address, Token: func() string {
		token := tokens[0]
		tokens = tokens[1:]
		return token
	}})
	for _, own := range []string{"", "", "", "reader"} {
		if err := c.Do(t.Context(), Call{Method: "GET", Path: "/", Token: own}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := dial(t, Config{Address: address}).Do(t.Context(), Call{Method: "GET", Path: "/"}, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Bearer first", "Bearer second", "", "Bearer reader", ""}; !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

func TestRefusal(t *testing.T) {
	for _, x := range []struct {
		name   string
		status int
		body   string
		want   Refusal
		text   string
	}{
		{"with all that it can have", 409, `{"reason":"out-of-step","detail":"a <b>","expected":7,"heldBy":"x"}`,
			Refusal{Status: 409, Reason: "out-of-step", Detail: "a <b>", Expected: 7}, "GET /v0/x: refused: 409 out-of-step"},
		{"a word and a status that nobody knows", 418, `{"reason":"sunspots"}`, Refusal{Status: 418, Reason: "sunspots"},
			"GET /v0/x: refused: 418 sunspots"},
		{"of the server's own", 503, `{"reason":"busy"}`, Refusal{Status: 503, Reason: "busy"},
			"GET /v0/x: refused: 503 busy"},
		{"a wrong token", 401, ``, Refusal{Status: 401}, "GET /v0/x: refused: 401"},
		{"a reason that is no word", 400, `{"reason":"secret=1","detail":"d"}`, Refusal{Status: 400, Detail: "d"},
			"GET /v0/x: refused: 400"},
	} {
		c := dial(t, Config{Address: serve(t, says(x.status, x.body))})
		_, err := Get[lamp](t.Context(), c, "/v0/x", nil)
		no, is := errors.AsType[*Refusal](err)
		if !is {
			t.Errorf("%s: %v", x.name, err)
			continue
		}
		got := Refusal{Status: no.Status, Reason: no.Reason, Detail: no.Detail, Expected: no.Expected}
		if got.Status != x.want.Status || got.Reason != x.want.Reason || got.Detail != x.want.Detail ||
			got.Expected != x.want.Expected || err.Error() != x.text {
			t.Errorf("%s: %+v, %q", x.name, got, err)
		}
	}
}

// An API may have more in its refusals.
func TestTheRestOfARefusal(t *testing.T) {
	c := dial(t, Config{Address: serve(t, says(409, `{"reason":"held","heldBy":{"gpu-1":"tray-1"}}`))})
	no, _ := errors.AsType[*Refusal](c.Do(t.Context(), Call{Method: "POST", Path: "/"}, nil))
	var more struct {
		HeldBy map[string]string `json:"heldBy"`
	}
	if err := no.Read(&more); err != nil || more.HeldBy["gpu-1"] != "tray-1" {
		t.Errorf("%+v, %v", more, err)
	}
	if err := (&Refusal{Status: 401}).Read(&more); !errors.Is(err, ErrNotAPI) {
		t.Errorf("one without a body: %v", err)
	}
}

// None of these quotes what was answered.
func TestWhatIsNoAnswer(t *testing.T) {
	const secret = "hunter2"
	for name, x := range map[string]struct {
		h    http.HandlerFunc
		want error
	}{
		"no JSON":                     {says(200, secret), ErrNotAPI},
		"nothing where there is more": {says(200, ""), ErrNotAPI},
		"another type":                {says(200, `{"room":["`+secret+`"]}`), ErrNotAPI},
		"a gateway":                   {says(502, `<html>`+secret), ErrNotAPI},
		"a redirect":                  {says(307, secret), ErrNotAPI},
		"too long":                    {says(200, `{"room":"`+secret+strings.Repeat("a", 100)+`"}`), bounded.ErrTooLong},
		"cut off": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "50")
			io.WriteString(w, secret)
		}, ErrNoAnswer},
		"no HTTP": {func(w http.ResponseWriter, _ *http.Request) {
			c, _, _ := w.(http.Hijacker).Hijack()
			io.WriteString(c, secret+"\r\n\r\n")
			c.Close()
		}, ErrNoAnswer},
	} {
		var asked atomic.Int32
		c := dial(t, Config{MaxAnswer: 60, Address: serve(t, func(w http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			x.h(w, r)
		})})
		_, err := Post[lamp](t.Context(), c, "/v0/x", nil)
		if !errors.Is(err, x.want) || strings.Contains(err.Error(), secret) || !strings.HasPrefix(err.Error(), "POST /v0/x: ") {
			t.Errorf("%s: %v, want %v", name, err, x.want)
		}
		if n := asked.Load(); n != 1 {
			t.Errorf("%s: asked %d times", name, n)
		}
	}
}

func TestAnAnswerOfTheMostBytes(t *testing.T) {
	const body = `{"room":"hall"}`
	address := serve(t, says(200, body))
	if _, err := Get[lamp](t.Context(), dial(t, Config{Address: address, MaxAnswer: int64(len(body))}), "/", nil); err != nil {
		t.Error(err)
	}
}

func TestNobodyIsThere(t *testing.T) {
	c := dial(t, Config{Address: "unix:" + filepath.Join(isolate.SocketDir(t), "none")})
	err := c.Do(t.Context(), Call{Method: "GET", Path: "/"}, nil)
	if !errors.Is(err, ErrNoAnswer) || !strings.Contains(err.Error(), "no such file") {
		t.Error(err)
	}
}

func TestUnixSocket(t *testing.T) {
	path := filepath.Join(isolate.SocketDir(t), "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	s := &httptest.Server{Listener: l, Config: &http.Server{Handler: says(200, `{"room":"hall"}`)}}
	s.Start()
	defer s.Close()
	if got, err := Get[lamp](t.Context(), dial(t, Config{Address: "unix:" + path}), "/", nil); err != nil || got.Room != "hall" {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestTLS(t *testing.T) {
	s := isolate.Server(t, says(200, `{"room":"hall"}`))
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	trusting := s.Client().Transport.(*http.Transport).TLSClientConfig
	got, err := Get[lamp](t.Context(), dial(t, Config{Address: s.URL, TLS: trusting}), "/", nil)
	if err != nil || got.Room != "hall" {
		t.Errorf("%+v, %v", got, err)
	}
	_, err = Get[lamp](t.Context(), dial(t, Config{Address: s.URL}), "/", nil)
	if !errors.Is(err, ErrNoAnswer) || !strings.Contains(err.Error(), "nobody who is trusted signed it") {
		t.Errorf("a certificate that nobody trusts: %v", err)
	}
}

func TestAddresses(t *testing.T) {
	for _, address := range []string{"http://127.0.0.1:1", "http://[::1]:1/", "https://host", "unix:/a"} {
		if _, err := Dial(Config{Address: address}); err != nil {
			t.Errorf("%q: %v", address, err)
		}
	}
	for _, address := range []string{"", "host:1", "unix:", "unix:a", "ftp://host", "http://", "http://:1", "http://host?a=b",
		"http://me:hunter2@host", "http://host/v0", "http://host?", "http://host#a", "http://ho st", "http://hunter2:x"} {
		if _, err := Dial(Config{Address: address}); err != ErrAddress { //nolint:errorlint // it has no more words
			t.Errorf("%q: %v", address, err)
		}
	}
	for _, address := range []string{"http://host", "unix:/a"} {
		if _, err := Dial(Config{Address: address, TLS: &tls.Config{}}); !errors.Is(err, ErrPlain) {
			t.Errorf("%q with TLS: %v", address, err)
		}
	}
}

// held is a server that never answers, and tells of each request.
func held(t *testing.T) (address string, asked chan struct{}) {
	asked = make(chan struct{})
	return serve(t, func(_ http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		<-r.Context().Done()
	}), asked
}

func TestLimits(t *testing.T) {
	address, asked := held(t)
	for _, x := range []struct {
		name string
		ask  func(context.Context, *Client) error
		want time.Duration
	}{
		{"the usual one", func(ctx context.Context, c *Client) error {
			return c.Do(ctx, Call{Method: "GET", Path: "/"}, nil)
		}, 10 * time.Second},
		{"one of the call", func(ctx context.Context, c *Client) error {
			return c.Do(ctx, Call{Method: "POST", Path: "/", Limit: 5 * time.Minute}, nil)
		}, 5 * time.Minute},
		{"beside a context that tells no deadline", func(ctx context.Context, c *Client) error {
			ctx, cancel := clock.WithTimeout(ctx, nil, time.Hour)
			defer cancel()
			return c.Do(ctx, Call{Method: "GET", Path: "/"}, nil)
		}, 10 * time.Second},
		{"beyond a wait", func(ctx context.Context, c *Client) error {
			_, err := Changes[lamp](ctx, c, "/", 0, time.Minute)
			return err
		}, 70 * time.Second},
	} {
		clk := clocktest.NewByHand(time.Unix(0, 0))
		c := dial(t, Config{Address: address, Clock: clk})
		failed := make(chan error, 1)
		go func() { failed <- x.ask(context.Background(), c) }()
		<-asked
		clk.Ring(t, x.want)
		if err := <-failed; !errors.Is(err, ErrNoAnswer) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: %v", x.name, err)
		}
	}
}

// Who has a deadline gets no other.
func TestADeadlineOfTheCallers(t *testing.T) {
	address, asked := held(t)
	clk := clocktest.NewSpy(time.Unix(0, 0))
	c := dial(t, Config{Address: address, Clock: clk})
	ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
	failed := make(chan error, 1)
	go func() { failed <- c.Do(ctx, Call{Method: "GET", Path: "/", Limit: time.Second}, nil) }()
	<-asked
	cancel()
	if err := <-failed; !errors.Is(err, ErrNoAnswer) || !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if clk.Armed(time.Second)+clk.Armed(usualLimit) != 0 {
		t.Error("it has a limit beside")
	}
}

func TestABodyWithNoJSON(t *testing.T) {
	c := dial(t, Config{Address: "http://127.0.0.1:1"})
	err := c.Do(t.Context(), Call{Method: "POST", Path: "/v0/x", Body: make(chan int)}, nil)
	if err == nil || errors.Is(err, ErrNoAnswer) {
		t.Error(err)
	}
}

// What is JSON already keeps its order and its numbers, and an answer also its blanks.
func TestRawJSON(t *testing.T) {
	const raw, sent = `{"b": 1.50, "a": "<"}`, `{"b":1.50,"a":"<"}`
	var got string
	c := dial(t, Config{Address: serve(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		io.WriteString(w, raw)
	})})
	answer, err := Post[json.RawMessage](t.Context(), c, "/", json.RawMessage(raw))
	if err != nil || got != sent || string(answer) != raw {
		t.Errorf("sent %s, got %s, %v", got, answer, err)
	}
}

// A connection is used again, also by calls that were side by side.
func TestConnectionsAreKept(t *testing.T) {
	var opened atomic.Int32
	all := make(chan struct{})
	var inside atomic.Int32
	s := isolate.Server(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		if inside.Add(1) == keptOpen {
			close(all)
		}
		<-all
	}))
	s.Config.ConnState = func(_ net.Conn, to http.ConnState) {
		if to == http.StateNew {
			opened.Add(1)
		}
	}
	s.Start()
	c := dial(t, Config{Address: s.URL})
	for range 2 {
		done := make(chan error)
		for range keptOpen {
			go func() { done <- c.Do(t.Context(), Call{Method: "GET", Path: "/"}, nil) }()
		}
		for range keptOpen {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	}
	if n := opened.Load(); n != keptOpen {
		t.Errorf("%d connections for %d calls side by side", n, keptOpen)
	}
}
