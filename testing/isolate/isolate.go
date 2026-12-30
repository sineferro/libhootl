// SPDX-License-Identifier: BSD-3-Clause

// Package isolate gives a test its own resources, so that tests that run at the same time do not disturb each other: an address
// to listen at, a directory for sockets, and a server at an address of its own. It also checks that a test leaves no file open.
package isolate

import (
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sineferro/libhootl/net/tlscert"
)

// SocketDir returns a new directory for unix sockets, and removes it after the test. It is in /tmp and has a short name. The path
// of a socket can have only about a hundred bytes, which T.TempDir may exceed.
func SocketDir(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "t")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

// Server returns httptest.NewUnstartedServer(h), listening at a Loopback address. The caller may change it, and has to start it.
// It is closed after the test. With StartTLS it has a certificate for its address, which its Client trusts. The certificate of
// httptest would be for 127.0.0.1 only.
//
// If the test needs no real socket, httptest.NewTestServer is the better choice.
func Server(t testing.TB, h http.Handler) *httptest.Server {
	t.Helper()
	l, err := net.Listen("tcp", Loopback())
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tlscert.SelfSigned(x509.Certificate{
		SerialNumber: big.NewInt(1), IPAddresses: []net.IP{l.Addr().(*net.TCPAddr).IP},
		NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		l.Close()
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h} //nolint:gosec // only the test's own clients reach it, and it may set limits of its own
	s := &httptest.Server{Listener: l, Config: srv, TLS: &tls.Config{Certificates: []tls.Certificate{cert}}}
	t.Cleanup(s.Close)
	return s
}

// LeavesNoFileOpen runs f, and fails the test for each file, pipe or socket that is open after f and was not open before. No
// other test may run at the same time.
//
// Go opens some files once and keeps them, such as the poller for the first connection. So call f once before the check.
// LeavesNoFileOpen skips the test on systems other than Linux, which do not list the open files.
func LeavesNoFileOpen(t testing.TB, f func()) {
	t.Helper()
	before := open(t)
	f()
	for fd, file := range open(t) {
		// By what it is, not by how many there are: the collector may close a file of an earlier test meanwhile.
		if before[fd] != file {
			t.Errorf("%s is left open, as descriptor %s", file, fd)
		}
	}
}

func open(t testing.TB) map[string]string {
	t.Helper()
	const dir = "/proc/self/fd"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Skip("the system does not say which files are open: ", err)
	}
	all := map[string]string{}
	for _, e := range entries {
		// That of the directory itself is closed by now.
		if file, err := os.Readlink(filepath.Join(dir, e.Name())); err == nil {
			all[e.Name()] = file
		}
	}
	return all
}
