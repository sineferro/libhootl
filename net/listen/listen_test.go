// SPDX-License-Identifier: BSD-3-Clause

package listen_test

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/net/listen"
	"github.com/sineferro/libhootl/net/unixsocket"
)

// Who can reach an address: only this computer, or others too. none is for a text that is no address.
const (
	local  = "local"
	public = "public"
	none   = "none"
)

var addresses = map[string]string{
	"127.0.0.1:0":                local,
	"127.0.0.1:65535":            local,
	"127.255.255.254:80":         local,
	"[::1]:0":                    local,
	"[0:0:0:0:0:0:0:1]:80":       local,
	"[::ffff:127.0.0.1]:80":      local,
	"[::ffff:7f00:1]:80":         local,
	"unix:/run/a.sock":           local,
	"unix:/a b:80":               local,
	"0.0.0.0:0":                  public,
	"[::]:0":                     public,
	"[::ffff:0.0.0.0]:0":         public,
	":80":                        public,
	":0":                         public,
	"[::1%lo]:80":                public, // a zone says that it is of a link, whatever the kernel makes of it
	"[fe80::1%eth0]:80":          public,
	"[::127.0.0.1]:80":           public, // an old form, and no address of IPv4
	"[::2]:80":                   public,
	"[64:ff9b::127.0.0.1]:80":    public, // which a gateway translates
	"[::ffff:192.0.2.1]:80":      public,
	"128.0.0.1:80":               public,
	"126.255.255.255:80":         public,
	"192.0.2.1:80":               public,
	"255.255.255.255:80":         public,
	"localhost:80":               none, // what a name leads to is for others to say
	"localhost.:80":              none,
	"127.0.0.1.example.com:80":   none,
	"ip6-localhost:80":           none,
	"127.1:80":                   none,
	"2130706433:80":              none,
	"0x7f.0.0.1:80":              none,
	"127.0.0.01:80":              none,
	"[::ffff:127.0.0.1%lo]:80":   none,
	"[127.0.0.1]:80":             none,
	"::1:80":                     none,
	"[]:80":                      none,
	"127.0.0.1":                  none,
	"127.0.0.1:":                 none,
	"127.0.0.1:http":             none,
	"127.0.0.1:65536":            none,
	"127.0.0.1:-1":               none,
	"127.0.0.1:+80":              none,
	" 127.0.0.1:80":              none,
	"127.0.0.1:80 ":              none,
	"127.0.0.1:80:80":            none,
	"127.0.0.1,0.0.0.0:80":       none,
	"":                           none,
	":":                          none,
	":http":                      none,
	"::80":                       none,
	"*:80":                       none,
	"unix:":                      none,
	"unix:a.sock":                none,
	"unix:@a":                    none, // is no file, and open to everybody here
	"unix:\x00a":                 none,
	"UNIX:/run/a.sock":           none,
	"/run/a.sock":                none,
	"http://127.0.0.1:80":        none,
	"unix://run/a.sock/../b":     local,
	"tcp:127.0.0.1:80":           none,
	"127.0.0.1:80\n0.0.0.0:80":   none,
	"[::1]:80%lo":                none,
	"[::1":                       none,
	"\x7f\x00\x00\x01:80":        none,
	"127.0.0.1\x00.example.c:80": none,
}

func TestLocal(t *testing.T) {
	for address, is := range addresses {
		if got := listen.Local(address); got != (is == local) {
			t.Errorf("Local(%q) = %v, and it is %s", address, got, is)
		}
	}
}

// At refuses before it opens a socket, so this test can try every address.
func TestRefused(t *testing.T) {
	for address, is := range addresses {
		if is == local {
			continue
		}
		want := listen.ErrPublic
		if is == none {
			want = listen.ErrAddress
			if l, err := listen.At(address, true); !errors.Is(err, want) || l != nil {
				t.Errorf("At(%q) for all = %v, %v, want %v", address, l, err, want)
			}
		}
		if l, err := listen.At(address, false); !errors.Is(err, want) || l != nil {
			t.Errorf("At(%q) = %v, %v, want %v", address, l, err, want)
		}
	}
}

// reaches says whether l itself answers at the host, and not another program that has the port there.
func reaches(t *testing.T, network, host string, l net.Listener) bool {
	t.Helper()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	c, err := net.Dial(network, net.JoinHostPort(host, port))
	if err != nil {
		return false
	}
	defer c.Close()
	// The wait is long for a busy computer, and is over at once unless another program answered.
	if err := l.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	for {
		got, err := l.Accept()
		if err != nil {
			return false
		}
		got.Close()
		if got.RemoteAddr().String() == c.LocalAddr().String() {
			return true
		}
	}
}

// Another program may have the port of l at the address of the other family.
func TestReachesNoOther(t *testing.T) {
	l, err := listen.At("[::1]:0", false)
	if err != nil {
		t.Skipf("there is no IPv6: %v", err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	other, err := net.Listen("tcp4", "127.0.0.1:"+port)
	if err != nil {
		t.Skipf("another program has the port: %v", err)
	}
	defer other.Close()
	if reaches(t, "tcp4", "127.0.0.1", l) || !reaches(t, "tcp6", "::1", l) {
		t.Error("the listener of another is taken for its own")
	}
}

func TestAt(t *testing.T) {
	six := false
	if l, err := net.Listen("tcp6", "[::1]:0"); err == nil {
		l.Close()
		six = true
	}
	for _, c := range []struct {
		address, at string // what it has without its port
		public      bool
		v4, v6      bool // who reaches it
	}{
		{"127.0.0.1:0", "127.0.0.1", false, true, false},
		{"127.0.0.1:0", "127.0.0.1", true, true, false},
		{"[::ffff:127.0.0.1]:0", "127.0.0.1", false, true, false},
		{"[::1]:0", "[::1]", false, false, true},
		{"0.0.0.0:0", "0.0.0.0", true, true, false}, // net would take it for [::], and serve IPv6 too
		{"[::ffff:0.0.0.0]:0", "0.0.0.0", true, true, false},
		{"[::]:0", "[::]", true, true, true},
		{":0", "[::]", true, true, true},
	} {
		if c.v6 && !six {
			t.Logf("%s: not tried, as there is no IPv6", c.address)
			continue
		}
		l, err := listen.At(c.address, c.public)
		if err != nil {
			t.Errorf("At(%q) = %v", c.address, err)
			continue
		}
		at := listen.Address(l)
		if host, port, _ := strings.Cut(at, c.at+":"); host != "" || port == "" || port == "0" {
			t.Errorf("%s is at %s, want %s and a port", c.address, at, c.at)
		}
		if v4, v6 := reaches(t, "tcp4", "127.0.0.1", l), reaches(t, "tcp6", "::1", l); v4 != c.v4 || v6 != c.v6 {
			t.Errorf("%s is reached by IPv4: %v, by IPv6: %v; want %v, %v", c.address, v4, v6, c.v4, c.v6)
		}
		if again, err := listen.At(at, c.public); err == nil || errors.Is(err, listen.ErrAddress) ||
			errors.Is(err, listen.ErrPublic) {
			t.Errorf("%s is taken, and At gives %v, %v", at, again, err)
		}
		l.Close()
	}
}

func TestAtASocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ls") // short enough for a socket's path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s")
	l, err := listen.At("unix:"+path, false)
	if err != nil {
		t.Fatal(err)
	}
	if at := listen.Address(l); at != "unix:"+path {
		t.Errorf("it is at %s", at)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode() != fs.ModeSocket|0o600 {
		t.Errorf("the file is %v (%v), want a socket of its owner alone", fi, err)
	}
	if l, err := listen.At("unix:"+path, false); !errors.Is(err, unixsocket.ErrHeld) || l != nil {
		t.Errorf("a second = %v, %v", l, err)
	}
	if err := l.Close(); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("once closed it is there still: %v", err)
	}
}

// Package net must agree that a local address is a loopback address.
func FuzzLocal(f *testing.F) {
	for address := range addresses {
		f.Add(address)
	}
	f.Fuzz(func(t *testing.T, address string) {
		if !listen.Local(address) || strings.HasPrefix(address, "unix:/") {
			return
		}
		host, _, err := net.SplitHostPort(address)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			t.Errorf("Local(%q), and net has the host %q of it, %v", address, host, err)
		}
	})
}
