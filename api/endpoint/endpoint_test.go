// SPDX-License-Identifier: BSD-3-Clause

package endpoint_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/api/endpoint"
	"github.com/sineferro/libhootl/api/operator"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/files/secret"
	"github.com/sineferro/libhootl/net/listen"
	"github.com/sineferro/libhootl/net/tlscert"
	"github.com/sineferro/libhootl/testing/await"
	"github.com/sineferro/libhootl/testing/isolate"
)

const (
	admins  = "the-token-of-the-admin"
	another = "another-token-of-the-admin"
	readers = "a-token-that-may-only-read"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// put writes a file in one step, as what replaces a file of a running program does.
func put(t testing.TB, path, text string) string {
	t.Helper()
	must(t, os.WriteFile(path+".new", []byte(text), 0o600))
	must(t, os.Rename(path+".new", path))
	return path
}

// issue writes a certificate and its key, and returns their paths and a client that trusts only this certificate.
func issue(t testing.TB, dir string) (cert, key string, client *http.Client) {
	t.Helper()
	pair, err := tlscert.SelfSigned(x509.Certificate{DNSNames: []string{"endpoint.example"},
		NotAfter: time.Now().Add(time.Hour)})
	must(t, err)
	secret, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	must(t, err)
	text := func(kind string, b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}))
	}
	cert = put(t, filepath.Join(dir, "cert"), text("CERTIFICATE", pair.Certificate[0]))
	key = put(t, filepath.Join(dir, "key"), text("PRIVATE KEY", secret))
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	must(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return cert, key, &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "endpoint.example"}}}
}

// roles answers with the role that a token has.
func roles(t operator.Tokens) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		given := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if given == t.Admin() {
			w.Write([]byte("admin"))
			return
		}
		if t.Readers != nil {
			for _, token := range t.Readers() {
				if given == token {
					w.Write([]byte("reader"))
					return
				}
			}
		}
		w.Write([]byte("nobody"))
	})
}

// serve serves the servers until the test ends.
func serve(t testing.TB, handler func(operator.Tokens) http.Handler, all ...*endpoint.Server) {
	t.Helper()
	ctx, end := context.WithCancel(context.Background())
	over := make(chan error, len(all))
	for _, s := range all {
		go func() { over <- s.Serve(ctx, handler(s.Tokens())) }()
	}
	t.Cleanup(func() {
		end()
		for range all {
			if err := await.Within(t, over, "the end of a server"); err != nil {
				t.Error(err)
			}
		}
	})
}

func open(t testing.TB, c endpoint.Config) *endpoint.Server {
	t.Helper()
	s, err := endpoint.Open(c)
	must(t, err)
	t.Cleanup(s.Close)
	return s
}

func role(t testing.TB, client *http.Client, s *endpoint.Server, token string) string {
	t.Helper()
	r, err := http.NewRequest(http.MethodGet, s.Ready().API, nil)
	must(t, err)
	r.Header.Set("Authorization", "Bearer "+token)
	answer, err := client.Do(r)
	must(t, err)
	defer answer.Body.Close()
	b, err := io.ReadAll(answer.Body)
	must(t, err)
	return string(b)
}

func TestRefusals(t *testing.T) {
	dir := isolate.SocketDir(t)
	cert, key, _ := issue(t, dir)
	at := func(name, text string, mode os.FileMode) string {
		path := put(t, filepath.Join(dir, name), text)
		must(t, os.Chmod(path, mode))
		return path
	}
	good, short := at("good", admins, 0o600), at("short", "short", 0o600)
	openToken, openKey := at("open", admins, 0o640), filepath.Join(dir, "open-key")
	b, err := os.ReadFile(key)
	must(t, err)
	at("open-key", string(b), 0o604)
	type given = endpoint.Config
	const usage, refused = program.Usage, program.Refused
	const local, public = "127.0.0.1:0", "0.0.0.0:0"
	socket, made := "unix:"+filepath.Join(dir, "s"), filepath.Join(dir, "made")
	taken, err := net.Listen("tcp", local)
	must(t, err)
	defer taken.Close()

	for name, c := range map[string]struct {
		config given
		code   program.Code
		is     error // nil if the words are enough
		says   string
	}{
		"no address":                 {given{}, usage, listen.ErrAddress, ""},
		"a name":                     {given{Address: "localhost:0"}, usage, listen.ErrAddress, `"localhost:0"`},
		"a relative socket":          {given{Address: "unix:s"}, usage, listen.ErrAddress, ""},
		"an address in use":          {given{Address: taken.Addr().String(), TokenFile: made}, usage, nil, "in use"},
		"plain text beyond here":     {given{Address: public, TokenFile: made}, usage, listen.ErrPublic, "a certificate"},
		"no token beyond here":       {given{Address: public, PlainText: true}, usage, listen.ErrPublic, "give a token"},
		"no token beyond, with TLS":  {given{Address: public, Cert: cert, Key: key}, usage, listen.ErrPublic, "give a token"},
		"TLS at a socket":            {given{Address: socket, Cert: cert, Key: key}, usage, nil, "takes no certificate"},
		"a certificate alone":        {given{Address: local, Cert: cert}, usage, nil, "go together"},
		"a key alone":                {given{Address: local, Key: key}, usage, nil, "go together"},
		"a CA alone":                 {given{Address: local, ClientCA: cert}, usage, nil, "the server too"},
		"a certificate that is none": {given{Address: local, Cert: key, Key: key, TokenFile: made}, usage, nil, key},
		"a key open to others":       {given{Address: local, Cert: cert, Key: openKey}, refused, secret.ErrOpen, openKey},
		"a token open to others":     {given{Address: local, TokenFile: openToken}, refused, secret.ErrOpen, openToken},
		"readers open to others": {given{Address: local, ReadTokenFile: openToken}, refused, secret.ErrOpen,
			openToken},
		"a short token in a file": {given{Address: local, TokenFile: short}, usage, secret.ErrToken, short},
		"a short token":           {given{Address: local, Token: "MARKED"}, usage, secret.ErrToken, "by itself"},
		"a blank token":           {given{Address: local, Token: "\n"}, usage, secret.ErrToken, ""},
		"a short reader":          {given{Address: local, ReadToken: "MARKED"}, usage, secret.ErrToken, "only read"},
		"two tokens":              {given{Address: local, Token: admins, TokenFile: good}, usage, nil, "given twice"},
		"two sources of readers":  {given{Address: local, ReadToken: readers, ReadTokenFile: good}, usage, nil, "given twice"},
		"no directory for a new token": {given{Address: local, TokenFile: filepath.Join(dir, "none", "token")},
			usage, fs.ErrNotExist, ""},
		"no file of readers": {given{Address: local, ReadTokenFile: filepath.Join(dir, "none")}, usage,
			fs.ErrNotExist, ""},
		"a reader that is the admin": {given{Address: local, Token: admins, ReadToken: admins}, usage, nil, "is also"},
		"a file of readers with the admin": {given{Address: local, Token: admins, ReadTokenFile: good}, usage,
			secret.ErrTokens, "line 1"},
		"no tokens over TCP": {given{Address: local, NoTokens: true}, usage, nil, "unix:/path"},
		"no tokens, and no address": {given{Address: "tcp:/path", NoTokens: true}, usage, nil,
			"this API has no tokens, so its address is unix:/path"},
		"no tokens, and a token": {given{Address: socket, NoTokens: true, Token: admins}, usage, nil, "takes no tokens"},
		"no tokens, and readers": {given{Address: socket, NoTokens: true, ReadTokenFile: good}, usage, nil,
			"takes no tokens"},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := endpoint.Open(c.config)
			if err == nil {
				s.Close()
				t.Fatal("it was opened")
			}
			if program.CodeOf(err) != c.code || c.is != nil && !errors.Is(err, c.is) || !strings.Contains(err.Error(), c.says) {
				t.Errorf("code %d, %v; want code %d, %v and %q", program.CodeOf(err), err, c.code, c.is, c.says)
			}
			if strings.Contains(err.Error(), admins) || strings.Contains(err.Error(), "MARKED") {
				t.Errorf("the error quotes a token: %v", err)
			}
			for _, path := range []string{made, filepath.Join(dir, "s")} {
				if _, err := os.Lstat(path); err == nil {
					t.Errorf("it left %s", path)
				}
			}
		})
	}
}

// The listener of an Open that failed is gone, so the user can try again at the same address.
func TestAFailedOpenGivesTheAddressBack(t *testing.T) {
	at := isolate.Loopback()
	l, err := net.Listen("tcp", at)
	must(t, err)
	at = l.Addr().String()
	l.Close()
	if _, err := endpoint.Open(endpoint.Config{Address: at, Token: "short"}); err == nil {
		t.Fatal("a short token was taken")
	}
	open(t, endpoint.Config{Address: at, Token: admins})
}

func TestReady(t *testing.T) {
	type given = endpoint.Config
	dir := isolate.SocketDir(t)
	cert, key, _ := issue(t, dir)
	socket := "unix:" + filepath.Join(dir, "s")
	file := put(t, filepath.Join(dir, "token"), admins)
	t.Chdir(dir)
	for name, c := range map[string]struct {
		config given
		want   string // ADDR is the address of the listener
	}{
		"plain":     {given{Address: "127.0.0.1:0", TokenFile: "token"}, `{"api":"http://ADDR","tokenFile":"` + file + `"}`},
		"TLS":       {given{Address: "127.0.0.1:0", Token: admins, Cert: cert, Key: key}, `{"api":"https://ADDR"}`},
		"a socket":  {given{Address: socket, Token: admins}, `{"api":"` + socket + `"}`},
		"no tokens": {given{Address: socket, NoTokens: true}, `{"api":"` + socket + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t, c.config)
			b, err := json.Marshal(s.Ready())
			must(t, err)
			if want := strings.ReplaceAll(c.want, "ADDR", s.Addr().String()); string(b) != want {
				t.Errorf("%s, want %s", b, want)
			}
		})
	}
}

func TestATokenThatNobodyGave(t *testing.T) {
	first := open(t, endpoint.Config{Address: isolate.Loopback(), ReadToken: readers + "\n"})
	second, err := first.Beside(isolate.Loopback())
	must(t, err)
	serve(t, roles, first, second)
	token := first.Ready().Token
	if err := secret.CheckToken(token); err != nil || second.Ready().Token != token {
		t.Errorf("the tokens are %q and %q, %v", token, second.Ready().Token, err)
	}
	for _, s := range []*endpoint.Server{first, second} {
		if a, r, n := role(t, http.DefaultClient, s, token), role(t, http.DefaultClient, s, readers),
			role(t, http.DefaultClient, s, ""); a != "admin" || r != "reader" || n != "nobody" {
			t.Errorf("they are %s, %s and %s", a, r, n)
		}
	}
	if open(t, endpoint.Config{Address: "127.0.0.1:0"}).Ready().Token == token {
		t.Error("two programs have the same token")
	}
	if _, err := first.Beside("0.0.0.0:0"); !errors.Is(err, listen.ErrPublic) || program.CodeOf(err) != program.Usage {
		t.Errorf("beside it at an address for others: %v", err)
	}
}

func TestTheTokenFileIsMade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	first := open(t, endpoint.Config{Address: isolate.Loopback(), TokenFile: path})
	token, err := secret.Files{}.Token(path)
	must(t, err)
	next := open(t, endpoint.Config{Address: isolate.Loopback(), TokenFile: path})
	serve(t, roles, first, next)
	for _, s := range []*endpoint.Server{first, next} {
		if got := role(t, http.DefaultClient, s, token); got != "admin" || s.Ready().Token != "" {
			t.Errorf("the token of the file is that of %s, and the ready line has %q", got, s.Ready().Token)
		}
	}
}

type buffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestTokensThatAreReplaced(t *testing.T) {
	dir := t.TempDir()
	admin, reads := put(t, filepath.Join(dir, "token"), admins), put(t, filepath.Join(dir, "readers"), readers)
	var log buffer
	s := open(t, endpoint.Config{Address: isolate.Loopback(), TokenFile: admin, ReadTokenFile: reads,
		Log: slog.New(slog.NewTextHandler(&log, nil))})
	serve(t, roles, s)
	is := func(when string, want map[string]string) {
		t.Helper()
		for token, want := range want {
			if got := role(t, http.DefaultClient, s, token); got != want {
				t.Errorf("%s: %q is that of %s, want %s", when, token, got, want)
			}
		}
	}
	is("at first", map[string]string{admins: "admin", readers: "reader", another: "nobody"})
	put(t, admin, another)
	is("with another", map[string]string{admins: "nobody", readers: "reader", another: "admin"})
	put(t, admin, "MARKED")
	is("while it is broken", map[string]string{admins: "nobody", readers: "reader", another: "admin"})
	must(t, os.Remove(admin))
	is("while it is gone", map[string]string{another: "admin"})
	if _, err := os.Lstat(admin); err == nil {
		t.Error("a running program made the file again")
	}
	put(t, admin, admins)
	put(t, reads, "")
	is("at the end", map[string]string{admins: "admin", readers: "nobody", another: "nobody"})
	put(t, reads, admins)
	is("with the admin among the readers", map[string]string{admins: "admin", readers: "nobody", another: "nobody"})
	text := log.String()
	if strings.Count(text, "the operator API's token stays as it was") != 2 ||
		strings.Count(text, "the tokens that may only read stay as they were") != 1 {
		t.Errorf("the log is not one line for each mistake:\n%s", text)
	}
	for _, token := range []string{admins, another, readers, "MARKED"} {
		if strings.Contains(text, token) {
			t.Errorf("the log has the token %s", token)
		}
	}
}

// Else a reader could do everything once somebody copies the wrong token.
func TestTheReadersTokenIsNotTakenForTheAdmins(t *testing.T) {
	for name, c := range map[string]endpoint.Config{
		"by itself": {ReadToken: readers},
		"in a file": {ReadTokenFile: put(t, filepath.Join(t.TempDir(), "readers"), readers)},
	} {
		c.Address, c.TokenFile = isolate.Loopback(), put(t, filepath.Join(t.TempDir(), "token"), admins)
		s := open(t, c)
		serve(t, roles, s)
		put(t, c.TokenFile, readers)
		a, r := role(t, http.DefaultClient, s, admins), role(t, http.DefaultClient, s, readers)
		if a != "admin" || r != "reader" {
			t.Errorf("%s: they are %s and %s", name, a, r)
		}
		put(t, c.TokenFile, another)
		if a := role(t, http.DefaultClient, s, another); a != "admin" {
			t.Errorf("%s: after that the next token is that of %s", name, a)
		}
	}
}

func TestTheReadersTokenIsNotTheAdminsWhileTheReadersFileIsBroken(t *testing.T) {
	dir := t.TempDir()
	c := endpoint.Config{Address: isolate.Loopback(), TokenFile: put(t, filepath.Join(dir, "token"), admins),
		ReadTokenFile: put(t, filepath.Join(dir, "readers"), readers)}
	s := open(t, c)
	serve(t, roles, s)
	put(t, c.ReadTokenFile, readers+"\nshort")
	put(t, c.TokenFile, readers)
	a, r := role(t, http.DefaultClient, s, admins), role(t, http.DefaultClient, s, readers)
	if a != "admin" || r != "reader" {
		t.Errorf("they are %s and %s", a, r)
	}
}

func TestACertificateThatIsReplaced(t *testing.T) {
	dir := t.TempDir()
	cert, key, first := issue(t, dir)
	var log buffer
	s := open(t, endpoint.Config{Address: isolate.Loopback(), Token: admins, Cert: cert, Key: key,
		Log: slog.New(slog.NewTextHandler(&log, nil))})
	serve(t, roles, s)
	if got := role(t, first, s, admins); got != "admin" {
		t.Errorf("over TLS it is %s", got)
	}
	_, _, second := issue(t, dir)
	if got := role(t, second, s, admins); got != "admin" {
		t.Errorf("over TLS with a new certificate it is %s", got)
	}
	put(t, key, "broken")
	if got := role(t, second, s, admins); got != "admin" || !strings.Contains(log.String(), "certificate stays as it was") {
		t.Errorf("with a broken key it is %s, and the log is %q", got, &log)
	}
}

// What the user allows is allowed: files that others can read, and plain text for other computers.
func TestWhatTheUserAllows(t *testing.T) {
	dir := t.TempDir()
	cert, key, client := issue(t, dir)
	token, reads := put(t, filepath.Join(dir, "token"), admins), put(t, filepath.Join(dir, "readers"), readers)
	for _, path := range []string{key, token, reads} {
		must(t, os.Chmod(path, 0o644))
	}
	s := open(t, endpoint.Config{Address: isolate.Loopback(), TokenFile: token, ReadTokenFile: reads, Cert: cert, Key: key,
		InsecureFiles: true})
	serve(t, roles, s)
	if a, r := role(t, client, s, admins), role(t, client, s, readers); a != "admin" || r != "reader" {
		t.Errorf("with files that others can read they are %s and %s", a, r)
	}

	plain := open(t, endpoint.Config{Address: "0.0.0.0:0", Token: admins, PlainText: true})
	serve(t, roles, plain)
	if got := role(t, http.DefaultClient, plain, admins); got != "admin" {
		t.Errorf("in plain text it is %s", got)
	}
}

func TestNoTokens(t *testing.T) {
	path := filepath.Join(isolate.SocketDir(t), "s")
	s := open(t, endpoint.Config{Address: "unix:" + path, NoTokens: true})
	serve(t, func(tokens operator.Tokens) http.Handler {
		if tokens.Admin != nil || tokens.Readers != nil {
			t.Error("there are tokens")
		}
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	}, s)
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", path)
		}}}
	answer, err := client.Get("http://socket/")
	must(t, err)
	answer.Body.Close()
	if answer.StatusCode != http.StatusTeapot {
		t.Errorf("it answered %s", answer.Status)
	}
}

// A call that runs at the end can still answer.
func TestTheEnd(t *testing.T) {
	s := open(t, endpoint.Config{Address: isolate.Loopback(), Token: admins})
	ctx, end := context.WithCancel(t.Context())
	over := make(chan error, 1)
	go func() {
		over <- s.Serve(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			end()
			<-r.Context().Done()
			w.Write([]byte("done"))
		}))
	}()
	if got := role(t, http.DefaultClient, s, admins); got != "done" {
		t.Errorf("the call was answered %q", got)
	}
	if err := await.Within(t, over, "the end"); err != nil {
		t.Error(err)
	}
	if _, err := net.Dial("tcp", s.Addr().String()); err == nil {
		t.Error("it still listens")
	}
}

func TestAListenerThatFails(t *testing.T) {
	s := open(t, endpoint.Config{Address: isolate.Loopback(), Token: admins})
	s.Close()
	if err := s.Serve(t.Context(), roles(s.Tokens())); err == nil || program.CodeOf(err) != program.Internal {
		t.Errorf("it gave %v", err)
	}
}
