// SPDX-License-Identifier: BSD-3-Clause

package isolate_test

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/testing/isolate"
)

// told is a test that keeps what it is told is wrong.
type told struct {
	testing.TB
	wrong []string
}

func (*told) Helper()                     {}
func (r *told) Errorf(f string, a ...any) { r.wrong = append(r.wrong, fmt.Sprintf(f, a...)) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLoopback(t *testing.T) {
	l, err := net.Listen("tcp", isolate.Loopback())
	must(t, err)
	defer l.Close()
	if at := l.Addr().(*net.TCPAddr); !at.IP.IsLoopback() || at.Port == 0 {
		t.Errorf("listens at %v", at)
	}
}

func TestSocketDir(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), strings.Repeat("long", 40)))
	var dir string
	t.Run("a test with a name that is long too, and that leaves its socket there", func(t *testing.T) {
		dir = isolate.SocketDir(t)
		if other := isolate.SocketDir(t); other == dir {
			t.Errorf("%s is given twice", dir)
		}
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, strings.Repeat("s", 60))})
		must(t, err)
		l.SetUnlinkOnClose(false)
		must(t, l.Close())
	})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("%s after the test: %v, want it gone", dir, err)
	}
}

func TestServer(t *testing.T) {
	answers := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	for _, scheme := range []string{"http", "https"} {
		t.Run("over "+scheme, func(t *testing.T) {
			s := isolate.Server(t, answers)
			if s.Start(); scheme == "https" {
				s = isolate.Server(t, answers)
				s.StartTLS()
			}
			if at := s.Listener.Addr().String(); s.URL != scheme+"://"+at ||
				strings.HasPrefix(isolate.Loopback(), "127.0.0.1:") !=
					strings.HasPrefix(at, "127.0.0.1:") {
				t.Errorf("serves %s at %s, want a Loopback address", s.URL, at)
			}
			resp, err := s.Client().Get(s.URL)
			must(t, err)
			resp.Body.Close()
			if resp.StatusCode != http.StatusTeapot {
				t.Errorf("status %d, want the handler's", resp.StatusCode)
			}
		})
	}
	t.Run("its port is free after the test, started or not", func(t *testing.T) {
		var at []string
		t.Run("the test", func(t *testing.T) {
			started, not := isolate.Server(t, answers), isolate.Server(t, answers)
			started.Start()
			at = []string{started.Listener.Addr().String(), not.Listener.Addr().String()}
		})
		for _, one := range at {
			l, err := net.Listen("tcp", one)
			must(t, err)
			l.Close()
		}
	})
}

func TestLeavesNoFileOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held")
	must(t, os.WriteFile(path, nil, 0o600))
	// The kernel names a file by where it is, and TMPDIR may lead there by a link.
	path, err := filepath.EvalSymlinks(path)
	must(t, err)
	opened := func() *os.File { f, err := os.Open(path); must(t, err); return f }
	defer opened().Close() // which was open before

	r := &told{TB: t}
	isolate.LeavesNoFileOpen(r, func() { opened().Close() })
	if len(r.wrong) != 0 {
		t.Errorf("told %q of a file that is closed", r.wrong)
	}
	var f *os.File
	isolate.LeavesNoFileOpen(r, func() { f = opened() })
	if want := fmt.Sprintf("%s is left open, as descriptor %d", path, f.Fd()); len(r.wrong) != 1 || r.wrong[0] != want {
		t.Errorf("told %q, want %q", r.wrong, want)
	}
	r.wrong = nil
	isolate.LeavesNoFileOpen(r, func() {
		must(t, f.Close())
		dir, err := os.Open(filepath.Dir(path)) // in the place of the other
		must(t, err)
		t.Cleanup(func() { dir.Close() })
	})
	if len(r.wrong) != 1 {
		t.Errorf("told %q of a directory in the place of a file", r.wrong)
	}
}
