// SPDX-License-Identifier: BSD-3-Clause

package tlscert_test

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sineferro/libhootl/files/bounded"
	"github.com/sineferro/libhootl/net/tlscert"
)

func TestSelfSigned(t *testing.T) {
	made := func(tmpl x509.Certificate) *x509.Certificate {
		t.Helper()
		pair, err := tlscert.SelfSigned(tmpl)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
			t.Errorf("its own key did not sign it: %v", err)
		}
		return cert
	}
	got := made(x509.Certificate{SerialNumber: big.NewInt(7), DNSNames: []string{"a.example"}})
	if got.SerialNumber.Int64() != 7 || got.VerifyHostname("a.example") != nil {
		t.Errorf("serial number %v, names %v, want those of the template", got.SerialNumber, got.DNSNames)
	}
	if a, b := made(x509.Certificate{}), made(x509.Certificate{}); a.SerialNumber.Cmp(b.SerialNumber) == 0 {
		t.Errorf("two certificates without a serial number both got %v", a.SerialNumber)
	}
}

var noon = time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRead(t *testing.T) {
	dir := t.TempDir()
	pair, err := tlscert.SelfSigned(x509.Certificate{NotBefore: noon, NotAfter: noon.Add(24 * time.Hour)})
	must(t, err)
	for file, block := range map[string]pem.Block{"cert": {Type: "CERTIFICATE", Bytes: pair.Certificate[0]},
		"key": {Type: "PRIVATE KEY", Bytes: []byte("x")}} {
		must(t, os.WriteFile(filepath.Join(dir, file), pem.EncodeToMemory(&block), 0o600))
	}
	cert := filepath.Join(dir, "cert")
	broken := filepath.Join(dir, "broken")
	must(t, os.WriteFile(broken, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("x")}), 0o600))
	for _, c := range []struct {
		name, file string
		now        time.Time
		says       string
	}{
		{"valid", cert, noon.Add(time.Hour), ""},
		{"expired", cert, noon.Add(25 * time.Hour), "expired at 2026-02-01T12:00:00Z"},
		{"of later", cert, noon.Add(-time.Hour), "is not valid before 2026-01-31T12:00:00Z"},
		{"a key alone", filepath.Join(dir, "key"), noon, " has no PEM certificate"},
		{"broken", broken, noon, "a certificate in " + broken},
	} {
		_, all, err := tlscert.Read(c.file, c.now)
		if c.says == "" && (err != nil || len(all) != 1) ||
			c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s: %d certificates, %v, want %q", c.name, len(all), err, c.says)
		}
	}
}

// A file that is damaged or only half written must not pass for one with fewer certificates.
func TestReadDamagedCertificate(t *testing.T) {
	text := func() string {
		pair, err := tlscert.SelfSigned(x509.Certificate{NotBefore: noon, NotAfter: noon.Add(24 * time.Hour)})
		must(t, err)
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}))
	}
	a, b := text(), text()
	const begin, end = "-----BEGIN CERTIFICATE-----\n", "-----END CERTIFICATE-----\n"
	damaged := map[string]string{
		"with a space before each line":  " " + strings.ReplaceAll(strings.TrimSuffix(b, "\n"), "\n", "\n ") + "\n",
		"cut in the middle":              b[:len(b)/2] + "\n",
		"without an end line":            strings.TrimSuffix(b, end),
		"without a begin line":           strings.TrimPrefix(b, begin),
		"with a character of no base64":  b[:60] + "!" + b[61:],
		"with half of its end line":      strings.TrimSuffix(b, "-----\n") + "\n",
		"with half of its begin line":    strings.TrimPrefix(b, "--"),
		"joined to the next, in no line": strings.TrimSuffix(b, "\n") + b,
	}
	file := filepath.Join(t.TempDir(), "certs")
	for name, bad := range damaged {
		for where, text := range map[string]string{"first": bad + a, "last": a + bad, "alone": bad, "between": a + bad + a} {
			must(t, os.WriteFile(file, []byte(text), 0o600))
			if _, all, err := tlscert.Read(file, noon); err == nil || !strings.Contains(err.Error(), file) {
				t.Errorf("a certificate %s, %s: %d certificates, %v; want an error with the file's name", name, where,
					len(all), err)
			}
		}
	}
	// None of this is damage.
	notes := "# the next line is no -----BEGIN CERTIFICATE-----\n"
	must(t, os.WriteFile(file, []byte(notes+strings.ReplaceAll(a, "\n", " \r\n")+"\n"+notes+b), 0o600))
	if _, all, err := tlscert.Read(file, noon); err != nil || len(all) != 2 {
		t.Errorf("two whole certificates and notes: %d certificates, %v", len(all), err)
	}
}

// Reading a pipe that nobody writes to would never end, and a device may have no end.
func TestReadIsBounded(t *testing.T) {
	dir := t.TempDir()
	pipe, long := filepath.Join(dir, "pipe"), filepath.Join(dir, "long")
	must(t, syscall.Mkfifo(pipe, 0o600))
	must(t, os.WriteFile(long, make([]byte, 1<<20+1), 0o600))
	for file, want := range map[string]error{pipe: bounded.ErrNotRegular, "/dev/zero": bounded.ErrNotRegular,
		long: bounded.ErrTooLong} {
		if _, _, err := tlscert.Read(file, noon); !errors.Is(err, want) || !strings.Contains(err.Error(), file) {
			t.Errorf("%s gives %v, want %v and the file's name", file, err, want)
		}
	}
}
