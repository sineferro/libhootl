// SPDX-License-Identifier: BSD-3-Clause

// Package tlscert makes self-signed certificates and reads certificate files.
//
// SelfSigned is for a server that needs a certificate and was given none, such as a simulated device or a test. Its key is never
// written to a file. A client has to be told of the certificate, as nobody has signed it.
//
// Read is stricter than the readers of crypto/tls: it refuses a file in which any certificate is damaged or out of date. To serve
// with files that are renewed while the server runs, take package tlsfiles, which reads them with this one.
package tlscert

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"time"

	"github.com/sineferro/libhootl/files/bounded"
)

// SelfSigned makes the certificate that tmpl describes and signs it with a new P-256 key. The key exists only in memory. If tmpl
// has no serial number, the certificate gets a random one.
func SelfSigned(tmpl x509.Certificate) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	if tmpl.SerialNumber == nil {
		if tmpl.SerialNumber, err = rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127)); err != nil {
			return tls.Certificate{}, err
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

const maxFile = 1 << 20 // bytes. The certificates of all public authorities together are a quarter of that

// Read reads a PEM file and returns its bytes and the certificates in it. Blocks of other kinds, such as a key, are skipped.
//
// Unlike the readers in crypto/tls and crypto/x509, Read returns an error if any certificate in the file is damaged, has expired
// by now, or is not valid yet. So a file that ends within a certificate is refused, and not read as one with fewer. A
// half-written file that ends between two certificates looks whole: replace such a file in one step, as package wholefile does.
// Each error names the file. The file must be a regular file of at most 1 MiB with at least one certificate.
func Read(file string, now time.Time) ([]byte, []*x509.Certificate, error) {
	b, err := bounded.File(file, maxFile)
	if err != nil {
		return nil, nil, err
	}
	var all []*x509.Certificate
	for block, rest := pem.Decode(b); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, nil, fmt.Errorf("a certificate in %s: %w", file, err)
		}
		if now.After(c.NotAfter) {
			return nil, nil, fmt.Errorf("a certificate in %s expired at %s", file, c.NotAfter.Format(time.RFC3339))
		}
		if now.Before(c.NotBefore) {
			return nil, nil, fmt.Errorf("a certificate in %s is not valid before %s", file, c.NotBefore.Format(time.RFC3339))
		}
		all = append(all, c)
	}
	// pem.Decode skips a damaged block without a word.
	if begins, ends := lines(b, "-----BEGIN CERTIFICATE-----"), lines(b, "-----END CERTIFICATE-----"); begins != len(all) ||
		ends != len(all) {
		return nil, nil, fmt.Errorf("a certificate in %s is damaged", file)
	}
	if all == nil {
		return nil, nil, fmt.Errorf("%s has no PEM certificate", file)
	}
	return b, all, nil
}

// lines counts the lines of b that are text, apart from spaces around it.
func lines(b []byte, text string) (n int) {
	for line := range bytes.Lines(b) {
		if string(bytes.TrimSpace(line)) == text {
			n++
		}
	}
	return n
}
