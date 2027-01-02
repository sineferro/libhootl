// SPDX-License-Identifier: BSD-3-Clause

// Package endpoint opens the place where a program serves its operator API, from what the user gave on the command line: an
// address, files of tokens, a certificate. It holds the rules that such programs share, so that each of them refuses the same
// things, with the same exit code, and says in the same form where its API is.
//
// These rules hold:
//   - Plain text stays on this computer, unless Config.PlainText is set.
//   - Without tokens (Config.NoTokens) the address is a unix socket, which only its owner can open.
//   - A unix socket takes no certificate.
//   - A file of tokens or a key that other users can read is refused, unless Config.InsecureFiles is set.
//   - A program always has a token. If the user gave none, the program makes one, and Ready says where it is.
//
// The files are read again while the program runs, so a token or a certificate can be replaced without a restart. If a new file
// is broken, the last good one stays in use, and Config.Log gets a warning.
package endpoint

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sineferro/libhootl/api/operator"
	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/files/reread"
	"github.com/sineferro/libhootl/files/secret"
	"github.com/sineferro/libhootl/net/httpserver"
	"github.com/sineferro/libhootl/net/listen"
	"github.com/sineferro/libhootl/net/tlsfiles"
)

const grace = 2 * time.Second // for the calls that run at the end

var errSame = errors.New("the token that may only read is also the one that may do everything")

// Config is what the user gave. "" means that something was not given. Only Address is required.
type Config struct {
	Address string // in a form of listen.At

	TokenFile     string // the file of the token that may do everything. Open makes it if it is not there
	Token         string // the token itself, as from the environment, in place of TokenFile
	ReadTokenFile string // the file of the tokens that may only read, as secret.Files.Tokens reads it
	ReadToken     string // one such token itself, in place of ReadTokenFile
	NoTokens      bool   // the API has no tokens

	Cert, Key string // the PEM files of the server's certificate
	ClientCA  string // if given, clients must show a certificate that is signed by one in this file

	InsecureFiles bool // accept files of tokens and a key that other users can read or write
	PlainText     bool // accept an address that other computers can reach although there is no certificate

	// Profiles serves Go's profiles at /debug/pprof/, before the handler of Serve, to the token that may do everything, and with
	// NoTokens to all. Programs set it by their switch NAME_PROFILES, which package watch reads.
	Profiles bool

	Log *slog.Logger // gets what goes wrong while the server runs, nil to log nothing
}

// Ready says how to reach the API. Put it into the line that the program prints once it is ready. That line belongs on stdout and
// in no log, because Token is a secret.
type Ready struct {
	API       string `json:"api"`                 // http://IP:PORT, https://IP:PORT or unix:/path
	TokenFile string `json:"tokenFile,omitempty"` // the whole path of the file that has the token
	Token     string `json:"token,omitempty"`     // a token that Open made and that is in no file
}

// Server is a place for an API. Clients can connect to it, and wait until Serve answers them.
type Server struct {
	*access
	l net.Listener
}

// access is what the servers of one Open share.
type access struct {
	config  Config
	tls     *tls.Config   // nil for plain text
	admin   func() string // the token as it is now, nil with NoTokens
	readers func() []string
	listed  atomic.Pointer[[]string] // the last good ones of ReadTokenFile
	made    string                   // the token, if nobody gave one
}

// Open checks what the user gave and listens at the address. Call it before the slow part of a start, so that a mistake shows at
// once.
//
// If neither TokenFile nor Token is given, Open makes a token for this run. It does so only for an address that no other computer
// can reach: for any other, the user has to choose the token.
//
// The errors have the exit codes of package exitcode: Refused for a file that other users can read, and Usage for all others.
// They wrap the errors of listen, secret, tlsfiles and unixsocket. An Open that fails leaves no new token file behind, unless the
// tokens that may only read are what is wrong.
func Open(c Config) (*Server, error) {
	a := &access{config: c}
	if err := a.check(); err != nil {
		return nil, coded(err)
	}
	if c.Cert != "" {
		files := tlsfiles.Files{Cert: c.Cert, Key: c.Key, ClientCA: c.ClientCA, Insecure: c.InsecureFiles}
		var err error
		if a.tls, err = tlsfiles.Server(files, nil, a.stays("the operator API's certificate stays as it was")); err != nil {
			return nil, coded(err)
		}
	}
	s, err := a.listen(c.Address)
	if err != nil {
		return nil, coded(err)
	}
	if err := a.readTokens(); err != nil {
		s.Close()
		return nil, coded(err)
	}
	return s, nil
}

// Beside opens another server with the same tokens and the same certificate, for a program that serves several APIs. The rules
// and the errors are those of Open. Each server needs its own Serve and Close.
func (s *Server) Beside(address string) (*Server, error) {
	other, err := s.listen(address)
	return other, coded(err)
}

// Addr returns the address of the listener, with the port that the system picked if the user gave port 0.
func (s *Server) Addr() net.Addr { return s.l.Addr() }

// Ready says how to reach the API.
func (s *Server) Ready() Ready {
	r := Ready{API: listen.Address(s.l), TokenFile: s.config.TokenFile, Token: s.made}
	switch {
	case s.tls != nil:
		r.API = "https://" + r.API
	case s.l.Addr().Network() != "unix":
		r.API = "http://" + r.API
	}
	return r
}

// Close is for a server that will not be served. Serve closes it too, and a second Close does no harm.
func (s *Server) Close() { s.l.Close() }

// Tokens returns the tokens of the API, for the method Handler of operator.API. A token that is replaced while the program runs
// is followed. With Config.NoTokens there are none, and the handler is that of the method Open.
func (s *Server) Tokens() operator.Tokens { return operator.Tokens{Admin: s.admin, Readers: s.readers} }

// Serve answers requests until ctx ends, and then returns nil. Running calls get two more seconds to answer. Serve waits for
// them, so a call that ignores its context blocks it. If the listener fails first, Serve returns that error, which has no exit
// code. See httpserver.Serve for the limits of a client.
//
// Serve does not look at tokens. The handler has to do it, as api.Handler(server.Tokens()) does.
func (s *Server) Serve(ctx context.Context, handler http.Handler) error {
	if s.config.Profiles {
		handler = s.profiled(handler)
	}
	return httpserver.Serve(ctx, s.l, httpserver.Config{Handler: handler, TLS: s.tls, PlainText: s.config.PlainText,
		Log: s.config.Log, Grace: grace})
}

// check refuses what does not go together.
func (a *access) check() error {
	c := a.config
	switch {
	case (c.Cert == "") != (c.Key == ""):
		return errors.New("a certificate and its key go together: give both or neither")
	case c.ClientCA != "" && c.Cert == "":
		return errors.New("a CA for the certificates of clients needs a certificate of the server too")
	case c.TokenFile != "" && c.Token != "":
		return errors.New("the token is given twice, by itself and in a file: give one of the two")
	case c.ReadTokenFile != "" && c.ReadToken != "":
		return errors.New("tokens that may only read are given twice, by themselves and in a file: give one of the two")
	case c.NoTokens && c.TokenFile+c.Token+c.ReadTokenFile+c.ReadToken != "":
		return errors.New("this API takes no tokens")
	}
	return nil
}

func (a *access) listen(address string) (*Server, error) {
	unix, c := strings.HasPrefix(address, "unix:"), a.config
	err := listen.Check(address, c.Cert != "" || c.PlainText)
	switch {
	case !unix && c.NoTokens:
		return nil, fmt.Errorf("%q: this API has no tokens, so its address is unix:/path", address)
	case errors.Is(err, listen.ErrPublic):
		return nil, fmt.Errorf("%w: give a certificate and its key, or an address such as 127.0.0.1:0", err)
	case err != nil:
		return nil, err
	case unix && c.Cert != "":
		return nil, fmt.Errorf("%s: a unix socket takes no certificate", address)
	case !listen.Local(address) && c.TokenFile+c.Token == "":
		return nil, fmt.Errorf("%s: %w: give a token", address, listen.ErrPublic)
	}
	l, err := listen.At(address, true)
	if err != nil {
		return nil, err
	}
	return &Server{a, l}, nil
}

// readTokens reads the tokens for the first time, and makes one if there is none.
func (a *access) readTokens() error {
	c, files := &a.config, secret.Files{TakeOpen: a.config.InsecureFiles}
	switch token := strings.TrimSpace(c.Token); {
	case c.NoTokens:
		return nil
	case c.TokenFile != "":
		path, err := filepath.Abs(c.TokenFile)
		if err != nil {
			return err
		}
		c.TokenFile = path
		if _, err := files.OwnToken(path); err != nil {
			return err
		}
		last := "" // at first, what the readers' tokens are is checked below
		kept, err := reread.New(func() (string, error) {
			token, err := files.Token(path)
			switch {
			case err != nil:
			case last != "" && token != last && a.reads(token):
				err = errSame
			default:
				last = token
			}
			return token, err
		}, a.stays("the operator API's token stays as it was"))
		if err != nil {
			return err
		}
		a.admin = kept.Now
	case c.Token != "":
		if err := secret.CheckToken(token); err != nil {
			return fmt.Errorf("the token that was given by itself: %w", err)
		}
		a.admin = func() string { return token }
	default:
		a.made = rand.Text()
		a.admin = func() string { return a.made }
	}

	switch token := strings.TrimSpace(c.ReadToken); {
	case c.ReadTokenFile != "":
		kept, err := reread.New(func() ([]string, error) {
			tokens, err := files.Tokens(c.ReadTokenFile, a.admin())
			if err == nil {
				a.listed.Store(&tokens)
			}
			return tokens, err
		}, a.stays("the tokens that may only read stay as they were"))
		if err != nil {
			return err
		}
		a.readers = kept.Now
	case c.ReadToken != "":
		if err := secret.CheckToken(token); err != nil {
			return fmt.Errorf("the token that may only read: %w", err)
		}
		if token == a.admin() {
			return errSame
		}
		a.readers = func() []string { return []string{token} }
	}
	return nil
}

// reads says whether the token may only read.
func (a *access) reads(token string) bool {
	c := a.config
	if c.ReadTokenFile == "" {
		return token == strings.TrimSpace(c.ReadToken)
	}
	readers, err := secret.Files{TakeOpen: c.InsecureFiles}.Tokens(c.ReadTokenFile)
	if last := a.listed.Load(); err != nil && last != nil {
		readers = *last
	}
	return slices.Contains(readers, token)
}

func (a *access) stays(what string) func(error) {
	if a.config.Log == nil {
		return nil
	}
	return func(err error) { a.config.Log.Warn(what, "error", err) }
}

// coded gives an error of what the user gave its exit code.
func coded(err error) error {
	if err == nil {
		return nil
	}
	code := exitcode.Usage
	if errors.Is(err, secret.ErrOpen) {
		code = exitcode.Refused
	}
	return code.Of(fmt.Errorf("the operator API: %w", err))
}
