// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/sineferro/libhootl/files/bounded"
	"github.com/sineferro/libhootl/files/secret"
	"github.com/sineferro/libhootl/net/listen"
)

// maxCA is the most bytes that the file of certificates may have.
const maxCA = 32 << 10

// The switches, each behind the name of the program, as LAMP_TELL.
const (
	tellSwitch        = "TELL"
	tokenSwitch       = "TELL_TOKEN"
	caSwitch          = "TELL_CA"
	dsnSwitch         = "SENTRY_DSN"
	environmentSwitch = "SENTRY_ENVIRONMENT"
	profilesSwitch    = "PROFILES"
)

// prefix is what the switches of the program name begin with.
func prefix(name string) string { return strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_" }

// read reads the switches of the program name, and takes them out of the environment, so that no process that the program
// starts gets them. on says that somebody wants to be told. No error quotes a value.
func read(name string) (s settings, on bool, err error) {
	at := prefix(name)
	take := func(which string) string {
		value := os.Getenv(at + which)
		if err := os.Unsetenv(at + which); err != nil {
			panic(err) // only for a name that no program has
		}
		return value
	}
	s.URL, s.Token = take(tellSwitch), take(tokenSwitch)
	ca := take(caSwitch)
	s.DSN, s.Environment = take(dsnSwitch), take(environmentSwitch)
	profiles := take(profilesSwitch)
	wrong := func(which, what string) (settings, bool, error) {
		return settings{}, false, fmt.Errorf("%s%s %s", at, which, what)
	}
	s.Profiles = profiles == "yes"
	switch {
	case profiles != "" && !s.Profiles:
		return wrong(profilesSwitch, "is yes")
	case s.Environment != "" && !slices.Contains([]string{"program", "lab", "test"}, s.Environment):
		return wrong(environmentSwitch, "is program, lab or test")
	case s.URL == "" && s.Token != "":
		return wrong(tokenSwitch, "is given without "+at+tellSwitch)
	case s.URL == "" && ca != "":
		return wrong(caSwitch, "is given without "+at+tellSwitch)
	}
	if s.DSN != "" {
		u, err := address(s.DSN)
		if err != nil || u.User.Username() == "" || strings.HasSuffix(u.Path, "/") || u.Path == "" {
			return wrong(dsnSwitch, "is no DSN: https://KEY@HOST/PROJECT")
		}
	}
	if s.URL != "" {
		u, err := address(s.URL)
		if err != nil || u.User != nil || u.Fragment != "" {
			return wrong(tellSwitch, "is no address: https://HOST/PATH, or http:// for a loopback address")
		}
		if err := secret.CheckToken(s.Token); err != nil {
			return wrong(tokenSwitch, "is wrong: "+err.Error())
		}
		if ca != "" {
			pem, err := bounded.File(ca, maxCA)
			switch {
			case u.Scheme != "https":
				return wrong(caSwitch, "is for an address that is https")
			case err != nil:
				return wrong(caSwitch, "names a file that cannot be read")
			case !utf8.Valid(pem):
				return wrong(caSwitch, "names a file that is not text")
			case !x509.NewCertPool().AppendCertsFromPEM(pem):
				return wrong(caSwitch, "names a file without a certificate")
			}
			s.CA = string(pem)
		}
	}
	return s, s.URL != "" || s.DSN != "", nil
}

var errAddress = errors.New("not an address")

// address parses an address that is sent to. Without TLS it has to be on this computer.
func address(text string) (*url.URL, error) {
	u, err := url.Parse(text)
	// The watcher gets it in JSON, which has UTF-8 alone, as it does the certificates.
	if err != nil || !utf8.ValidString(text) || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, errAddress
	}
	if u.Scheme == "http" {
		port := u.Port()
		if port == "" {
			port = "80"
		}
		if !listen.Local(net.JoinHostPort(u.Hostname(), port)) {
			return nil, errAddress
		}
	}
	return u, nil
}
