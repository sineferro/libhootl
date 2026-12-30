// SPDX-License-Identifier: BSD-3-Clause

// Package tlsfiles configures the TLS of a server from certificate files. Another program may renew the files while the server
// runs.
package tlsfiles

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/files/reread"
	"github.com/sineferro/libhootl/files/secret"
	"github.com/sineferro/libhootl/net/tlscert"
)

const maxKey = 1 << 20 // bytes

// Files names the PEM files of a server.
type Files struct {
	Cert, Key string
	ClientCA  string // if set, clients must show a certificate that is signed by one in this file
	Insecure  bool   // accept a key file that other users can read
}

// Server returns the TLS configuration of a server that uses files. It returns an error if they cannot be used now.
//
// The files are read again for each connection, so a renewed certificate is used at once. If the new files are broken, the server
// goes on with the last good ones, and passes the error to told, but not the same error twice in a row. If told is nil, the error
// is dropped. The clock clk decides whether a certificate is valid, also for the certificates of clients. If clk is nil, it
// is the real clock.
func Server(files Files, clk clock.Clock, told func(error)) (*tls.Config, error) {
	if clk == nil {
		clk = clock.Real()
	}
	kept, err := reread.New(func() (*tls.Config, error) { return files.read(clk) }, told)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return kept.Now(), nil }}, nil
}

func (f Files) read(clk clock.Clock) (*tls.Config, error) {
	chain, _, err := tlscert.Read(f.Cert, clk.Now())
	if err != nil {
		return nil, err
	}
	key, err := secret.Files{TakeOpen: f.Insecure}.Read(f.Key, maxKey)
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair(chain, key)
	if err != nil {
		return nil, fmt.Errorf("the key %s of %s: %w", f.Key, f.Cert, err)
	}
	config := &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12, Time: clk.Now}
	if f.ClientCA == "" {
		return config, nil
	}
	_, signers, err := tlscert.Read(f.ClientCA, clk.Now())
	if err != nil {
		return nil, err
	}
	config.ClientAuth, config.ClientCAs = tls.RequireAndVerifyClientCert, x509.NewCertPool()
	for _, signer := range signers {
		config.ClientCAs.AddCert(signer)
	}
	return config, nil
}
