// SPDX-License-Identifier: BSD-3-Clause

package tlsfiles_test

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/files/secret"
	"github.com/sineferro/libhootl/net/tlscert"
	"github.com/sineferro/libhootl/net/tlsfiles"
)

var noon = time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// issue writes a certificate for a day from noon and its key, and gives it.
func issue(t testing.TB, dir, name string) tls.Certificate {
	t.Helper()
	pair, err := tlscert.SelfSigned(x509.Certificate{DNSNames: []string{name},
		NotBefore: noon, NotAfter: noon.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}})
	must(t, err)
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	must(t, err)
	for file, block := range map[string]pem.Block{"cert": {Type: "CERTIFICATE", Bytes: pair.Certificate[0]},
		"key": {Type: "PRIVATE KEY", Bytes: key}} {
		must(t, os.WriteFile(filepath.Join(dir, file), pem.EncodeToMemory(&block), 0o600))
	}
	return pair
}

// handshake is what the client and the server each say of one between them, and the name in the server's certificate.
func handshake(t testing.TB, server *tls.Config, own ...tls.Certificate) (name string, err error) {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	client := tls.Client(a, &tls.Config{InsecureSkipVerify: true, Certificates: own})
	done := make(chan error, 1)
	go func() {
		err := client.Handshake()
		a.Close()
		done <- err
	}()
	err = tls.Server(b, server).Handshake()
	b.Close()
	if cerr := <-done; err == nil {
		err = cerr
	}
	if all := client.ConnectionState().PeerCertificates; len(all) > 0 {
		name = all[0].DNSNames[0]
	}
	return name, err
}

func TestServer(t *testing.T) {
	dir := t.TempDir()
	issue(t, dir, "a.example")
	files := tlsfiles.Files{Cert: filepath.Join(dir, "cert"), Key: filepath.Join(dir, "key")}
	told := 0
	config, err := tlsfiles.Server(files, clock.NewDriven(noon), func(error) { told++ })
	must(t, err)
	want := func(name string, lines int) {
		t.Helper()
		if got, err := handshake(t, config); err != nil || got != name || told != lines {
			t.Errorf("it serves %s, %v, and told %d errors, want %s and %d", got, err, told, name, lines)
		}
	}
	want("a.example", 0)
	issue(t, dir, "b.example")
	want("b.example", 0)
	must(t, os.WriteFile(files.Cert, nil, 0o600))
	want("b.example", 1)
	want("b.example", 1)
	if _, err := tlsfiles.Server(files, clock.NewDriven(noon), nil); err == nil {
		t.Error("a server starts without a certificate")
	}
	issue(t, dir, "c.example")
	must(t, os.Chmod(files.Key, 0o644))
	if _, err := tlsfiles.Server(files, clock.NewDriven(noon), nil); !errors.Is(err, secret.ErrOpen) {
		t.Errorf("a key that all may read gives %v", err)
	}
}

func TestServerWithoutAClock(t *testing.T) {
	dir := t.TempDir()
	issue(t, dir, "a.example") // it has expired by now
	_, err := tlsfiles.Server(tlsfiles.Files{Cert: filepath.Join(dir, "cert"), Key: filepath.Join(dir, "key")}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("without a clock: %v, want the certificate expired by the real one", err)
	}
}

func TestServerWithClients(t *testing.T) {
	servers, clients := t.TempDir(), t.TempDir()
	issue(t, servers, "a.example")
	known := issue(t, clients, "client.example")
	config, err := tlsfiles.Server(tlsfiles.Files{Cert: filepath.Join(servers, "cert"), Key: filepath.Join(servers, "key"),
		ClientCA: filepath.Join(clients, "cert")}, clock.NewDriven(noon), nil)
	must(t, err)
	if _, err := handshake(t, config, known); err != nil {
		t.Errorf("a client that is known: %v", err)
	}
	if _, err := handshake(t, config); err == nil {
		t.Error("a client without a certificate is let in")
	}
	if _, err := handshake(t, config, issue(t, t.TempDir(), "other.example")); err == nil {
		t.Error("a client that another signed is let in")
	}
}
