// SPDX-License-Identifier: BSD-3-Clause

package unixsocket

import (
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/files/dirlock"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// socketDir returns a temporary directory with a short path. The one of t.TempDir may be too long for a socket.
func socketDir(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "us")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// left makes the socket file that a killed program leaves at path.
func left(t *testing.T, path string) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	must(t, err)
	ln.SetUnlinkOnClose(false)
	must(t, ln.Close())
}

// inUse binds a socket of a type to path and does not listen on it.
func inUse(kind int) func(t *testing.T, path string) {
	return func(t *testing.T, path string) {
		fd, err := syscall.Socket(syscall.AF_UNIX, kind, 0)
		must(t, err)
		t.Cleanup(func() { syscall.Close(fd) })
		must(t, syscall.Bind(fd, &syscall.SockaddrUnix{Name: path}))
	}
}

// paired makes a datagram socket at path that is connected to a peer. It takes nothing from anybody else.
func paired(t *testing.T, path string) {
	peer, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path + "p", Net: "unixgram"})
	must(t, err)
	t.Cleanup(func() { peer.Close() })
	c, err := net.DialUnix("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"},
		&net.UnixAddr{Name: path + "p", Net: "unixgram"})
	must(t, err)
	t.Cleanup(func() { c.Close() })
}

// bound makes a socket with Bind. The function that it returns closes it.
func bound(t *testing.T, path string) (end func() error, err error) {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	must(t, err)
	remove, err := Bind(fd, path)
	if err != nil {
		syscall.Close(fd)
		return nil, err
	}
	return func() error { return errors.Join(remove(), syscall.Close(fd)) }, nil
}

func connections(_ *testing.T, path string) (end func() error, err error) {
	l, err := Listen(path)
	if err != nil {
		return nil, err
	}
	return l.Close, nil
}

func datagrams(_ *testing.T, path string) (end func() error, err error) {
	c, err := ListenPacket(path)
	if err != nil {
		return nil, err
	}
	return c.Close, nil
}

var makers = map[string]func(t *testing.T, path string) (end func() error, err error){"Listen": connections,
	"ListenPacket": datagrams, "Bind": bound}

func TestWhatIsThere(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		place func(t *testing.T, path string)
		want  error
	}{
		{"nothing", func(*testing.T, string) {}, nil},
		{"a socket that a killed program left", left, nil},
		{"a socket bound and not yet listened on", inUse(syscall.SOCK_STREAM), ErrHeld},
		{"a datagram socket that is open", inUse(syscall.SOCK_DGRAM), ErrHeld},
		{"a datagram socket with a peer", paired, ErrHeld},
		{"a file", func(t *testing.T, path string) { must(t, os.WriteFile(path, nil, 0o600)) }, ErrNotSocket},
		{"a directory", func(t *testing.T, path string) { must(t, os.Mkdir(path, 0o700)) }, ErrNotSocket},
		{"a link to a socket that a killed program left", func(t *testing.T, path string) {
			left(t, path+"o")
			must(t, os.Symlink(path+"o", path))
		}, ErrNotSocket},
	} {
		for name, maker := range makers {
			t.Run(name+" at "+c.name, func(t *testing.T) {
				t.Parallel()
				dir := socketDir(t)
				path := filepath.Join(dir, "s")
				c.place(t, path)
				if got := Free(path); got != (c.want == nil) {
					t.Errorf("Free = %v", got)
				}
				was, _ := os.Lstat(path)
				end, err := maker(t, path)
				if c.want != nil {
					if now, _ := os.Lstat(path); !errors.Is(err, c.want) || !os.SameFile(was, now) {
						t.Errorf("it gave %v, and what was at the path is there still: %v; want %v, and it left there", err,
							os.SameFile(was, now), c.want)
					}
					return
				}
				must(t, err)
				if Free(path) {
					t.Error("the path is still free")
				}
				if fi, err := os.Lstat(path); err != nil || fi.Mode() != fs.ModeSocket|0o600 {
					t.Errorf("the file is %v (%v), want a socket of its owner alone", fi.Mode(), err)
				}
				must(t, end())
				if all, err := os.ReadDir(dir); err != nil || len(all) != 0 {
					t.Errorf("once ended it leaves %v (%v)", all, err)
				}
			})
		}
	}
}

func TestPath(t *testing.T) {
	t.Parallel()
	dir := socketDir(t)
	for name, path := range map[string]string{"none": "", "one that is no file's": "@" + filepath.Base(dir),
		"one with a NUL": dir + "/a\x00b", "one of a directory": dir + "/new/",
		"one that is too long": filepath.Join(dir, strings.Repeat("s", MaxPath))} {
		for kind, maker := range makers {
			if _, err := maker(t, path); !errors.Is(err, ErrPath) {
				t.Errorf("%s: %s gave %v, want ErrPath", name, kind, err)
			}
		}
		if Free(path) {
			t.Errorf("%s is free", name)
		}
	}
	nowhere := filepath.Join(dir, "none", "s")
	if _, err := Listen(nowhere); !errors.Is(err, fs.ErrNotExist) || Free(nowhere) {
		t.Errorf("a directory that is not there gave %v, and the path is free: %v", err, Free(nowhere))
	}
	if all, err := os.ReadDir(dir); err != nil || len(all) != 0 {
		t.Errorf("the refusals left %v (%v)", all, err)
	}
}

// If a program has locked the directory, a socket can still be made in it at once, also in place of an abandoned one.
func TestDirectoryThatIsLocked(t *testing.T) {
	t.Parallel()
	dir := socketDir(t)
	held, err := dirlock.Lock(dir)
	must(t, err)
	defer held.Close()
	left(t, filepath.Join(dir, "s"))
	synctest.Test(t, func(t *testing.T) {
		began := time.Now()
		l, err := Listen(filepath.Join(dir, "s"))
		must(t, err)
		must(t, l.Close())
		if waited := time.Since(began); waited != 0 {
			t.Errorf("it waited %v", waited)
		}
	})
}

// lockFile is the file that is locked while somebody makes a socket at path.
func lockFile(path string) string {
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".lock")
}

func flocked(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o600)
	must(t, err)
	must(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	return f
}

func TestAnotherIsMakingIt(t *testing.T) {
	t.Parallel()
	t.Run("and has done so in a moment", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(socketDir(t), "s")
		synctest.Test(t, func(t *testing.T) {
			other := flocked(t, lockFile(path))
			got := make(chan error, 1)
			go func() {
				l, err := Listen(path)
				if err == nil {
					err = l.Close()
				}
				got <- err
			}()
			synctest.Wait()
			select {
			case err := <-got:
				t.Fatalf("it did not wait: %v", err)
			default:
			}
			must(t, os.Remove(lockFile(path)))
			must(t, other.Close())
			if err := <-got; err != nil {
				t.Errorf("it was refused after that: %v", err)
			}
		})
	})
	t.Run("and hangs", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(socketDir(t), "s")
		synctest.Test(t, func(t *testing.T) {
			defer flocked(t, lockFile(path)).Close()
			began := time.Now()
			if _, err := Listen(path); !errors.Is(err, ErrHeld) {
				t.Errorf("it gave %v, want ErrHeld", err)
			}
			if waited := time.Since(began); waited < lockWait || waited > lockWait+lockPoll {
				t.Errorf("it waited %v, want %v", waited, lockWait)
			}
		})
	})
	t.Run("and was killed", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(socketDir(t), "s")
		must(t, os.WriteFile(lockFile(path), nil, 0o600))
		l, err := Listen(path)
		must(t, err)
		must(t, l.Close())
		if _, err := os.Lstat(lockFile(path)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("its file is there still: %v", err)
		}
	})
	t.Run("by a link that leads elsewhere", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(socketDir(t), "s")
		must(t, os.Symlink(path+"o", lockFile(path)))
		if l, err := Listen(path); err == nil {
			l.Close()
			t.Error("the link was followed")
		}
		if _, err := os.Lstat(path + "o"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a file was made where the link leads: %v", err)
		}
	})
}

// A program that waited for the lock may have opened a lock file that was removed since.
func TestLockFileOfBefore(t *testing.T) {
	t.Parallel()
	name := filepath.Join(socketDir(t), "l")
	f, err := os.Create(name)
	must(t, err)
	defer f.Close()
	if !isAt(f, name) {
		t.Error("a file is not at its name")
	}
	must(t, os.Remove(name))
	if isAt(f, name) {
		t.Error("a file that was removed is at its name")
	}
	must(t, os.WriteFile(name, nil, 0o600))
	if isAt(f, name) {
		t.Error("another file at the name is taken for the first")
	}
}

// Only one caller at a time has the lock, although each one makes a new lock file.
func TestLockIsOnes(t *testing.T) {
	t.Parallel()
	path := filepath.Join(socketDir(t), "s")
	var has atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				release, err := lock(path)
				if errors.Is(err, ErrHeld) {
					continue // it may be out of luck for long, among so many
				}
				if err != nil {
					t.Error(err)
					return
				}
				if n := has.Add(1); n != 1 {
					t.Errorf("%d have it", n)
				}
				runtime.Gosched()
				has.Add(-1)
				release()
			}
		})
	}
	wg.Wait()
}

// If several programs start at once on one path, exactly one gets the socket, and it stays there. An abandoned socket at the path
// does not change that.
func TestListenAtOnce(t *testing.T) {
	t.Parallel()
	path := filepath.Join(socketDir(t), "s")
	for i := range 50 {
		if i%2 == 0 {
			left(t, path)
		}
		lns := make([]*Listener, 4)
		var wg sync.WaitGroup
		for i := range lns {
			wg.Go(func() {
				var err error
				if lns[i], err = Listen(path); err != nil && !errors.Is(err, ErrHeld) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		held := 0
		for _, ln := range lns {
			if ln != nil {
				held++
			}
		}
		if c, err := net.Dial("unix", path); held != 1 || err != nil {
			t.Fatalf("%d of them have the socket, and a dial of it = %v", held, err)
		} else {
			c.Close()
		}
		for _, ln := range lns {
			if ln != nil {
				must(t, ln.Close())
			}
		}
	}
}

// Served must not open a connection, because the program that listens would take it for a client.
func TestServed(t *testing.T) {
	t.Parallel()
	dir := socketDir(t)
	at := func(name string) string { return filepath.Join(dir, name) }
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: at("listens"), Net: "unix"})
	must(t, err)
	defer ln.Close()
	left(t, at("left"))
	must(t, os.WriteFile(at("file"), nil, 0o600))
	must(t, os.Symlink(at("listens"), at("link")))
	gram, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: at("datagram"), Net: "unixgram"})
	must(t, err)
	defer gram.Close()
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	must(t, err)
	defer syscall.Close(fd)
	must(t, syscall.Bind(fd, &syscall.SockaddrUnix{Name: at("bound")}))
	for name, want := range map[string]bool{"listens": true, "bound": true, "link": true, "left": false, "file": false,
		"absent": false, "datagram": false} {
		if got := Served(at(name)); got != want {
			t.Errorf("%s: Served = %v, want %v", name, got, want)
		}
	}
	mine, err := net.Dial("unix", at("listens"))
	must(t, err)
	defer mine.Close()
	_, err = mine.Write([]byte("mine"))
	must(t, err)
	first, err := ln.Accept()
	must(t, err)
	defer first.Close()
	if b, err := io.ReadAll(io.LimitReader(first, 4)); string(b) != "mine" {
		t.Errorf("the program that listens was given a connection before the test's own: it reads %q, %v", b, err)
	}
}

// The name has one byte here. Where place adds a longer name to the directory, that is the hardest case.
func TestMaxPath(t *testing.T) {
	t.Parallel()
	dir := socketDir(t)
	for _, c := range []struct {
		long int
		want error
	}{{MaxPath, nil}, {MaxPath + 1, ErrPath}} {
		deep := filepath.Join(dir, strings.Repeat("d", c.long-len(dir)-len("//s")))
		must(t, os.Mkdir(deep, 0o700))
		for name, maker := range makers {
			end, err := maker(t, filepath.Join(deep, "s"))
			if !errors.Is(err, c.want) {
				t.Errorf("%s at a path of %d bytes gave %v, want %v", name, c.long, err, c.want)
			}
			if err == nil {
				must(t, end())
			}
		}
		if left, err := os.ReadDir(deep); err != nil || len(left) != 0 {
			t.Errorf("a path of %d bytes left %v (%v)", c.long, left, err)
		}
	}
}

// Close does not remove a file that somebody else has put at the path, even if it is called twice.
func TestCloseRemovesItsOwnAlone(t *testing.T) {
	t.Parallel()
	for name, maker := range makers {
		path := filepath.Join(socketDir(t), "s")
		end, err := maker(t, path)
		must(t, err)
		must(t, os.Remove(path))
		other, err := net.Listen("unix", path)
		must(t, err)
		must(t, end())
		if !Served(path) {
			t.Errorf("%s: the socket of another went with it", name)
		}
		other.Close()
	}
	path := filepath.Join(socketDir(t), "s")
	l, err := Listen(path)
	must(t, err)
	must(t, os.Link(path, path+"o")) // a file of the same number, as that of a new socket may be once this one is closed
	must(t, l.Close())
	must(t, os.Rename(path+"o", path))
	if err := l.Close(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("a second Close = %v", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("a second Close removed what was there since: %v", err)
	}
}

// Once the socket is closed, another program may replace it with a file that looks the same, so the file has to go first.
func TestFileGoesBeforeTheSocket(t *testing.T) {
	path := filepath.Join(socketDir(t), "s")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ListenPacket(path + "p")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		path   string
		remove *func() error
		close  func() error
	}{{path, &l.remove, l.Close}, {path + "p", &c.remove, c.Close}} {
		remove, open := *s.remove, false
		*s.remove = func() error {
			open = errors.Is(look(s.path), ErrHeld)
			return remove()
		}
		if err := s.close(); err != nil || !open {
			t.Errorf("%s: %v; the socket was open as its file was removed: %v", s.path, err, open)
		}
	}
}

func TestListener(t *testing.T) {
	t.Parallel()
	path := filepath.Join(socketDir(t), "s")
	l, err := Listen(path)
	must(t, err)
	defer l.Close()
	if a := l.Addr(); a.Network() != "unix" || a.String() != path {
		t.Errorf("Addr = %s %s, want unix %s", a.Network(), a, path)
	}
	c, err := net.Dial("unix", path)
	must(t, err)
	defer c.Close()
	taken, err := l.AcceptUnix()
	must(t, err)
	must(t, taken.Close())
}

func TestBindTakesDatagrams(t *testing.T) {
	t.Parallel()
	path := filepath.Join(socketDir(t), "s")
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	must(t, err)
	defer syscall.Close(fd)
	remove, err := Bind(fd, path)
	must(t, err)
	defer remove()
	c, err := net.Dial("unixgram", path)
	must(t, err)
	defer c.Close()
	_, err = c.Write([]byte("frame"))
	must(t, err)
	b := make([]byte, 16)
	if n, _, err := syscall.Recvfrom(fd, b, 0); err != nil || string(b[:n]) != "frame" {
		t.Errorf("it has %q, %v", b[:max(n, 0)], err)
	}
}

func TestPacketConn(t *testing.T) {
	t.Parallel()
	dir := socketDir(t)
	a, err := ListenPacket(filepath.Join(dir, "a"))
	must(t, err)
	defer a.Close()
	b, err := ListenPacket(filepath.Join(dir, "b"))
	must(t, err)
	defer b.Close()
	if at := a.LocalAddr(); at.Network() != "unixgram" || at.String() != filepath.Join(dir, "a") {
		t.Errorf("LocalAddr = %s %s", at.Network(), at)
	}
	_, err = a.WriteTo([]byte("frame"), b.LocalAddr())
	must(t, err)
	got := make([]byte, 16)
	must(t, b.SetReadDeadline(time.Now().Add(10*time.Second)))
	n, from, err := b.ReadFrom(got)
	if string(got[:n]) != "frame" || err != nil {
		t.Errorf("it has %q, %v", got[:n], err)
	}
	if runtime.GOOS == "linux" && from.String() != a.LocalAddr().String() {
		t.Errorf("the sender is %v", from)
	}
}
