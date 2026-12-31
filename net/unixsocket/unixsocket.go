// SPDX-License-Identifier: BSD-3-Clause

// Package unixsocket makes unix sockets that only their owner can open.
//
// A program that is killed leaves the file of its socket behind, and that file blocks the next bind. This package removes such a
// file first. It does not touch a socket that a running program still has open, or a file that is no socket.
//
// While it makes a socket at a.sock, there is a file .a.sock.lock beside it. A program that is killed at that moment leaves it,
// and the next socket at the path removes it.
package unixsocket

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// kernelMax is the longest path that the kernel takes, without its closing NUL.
const kernelMax = len(syscall.RawSockaddrUnix{}.Path) - 1

// The reasons why no socket can be made at a path.
var (
	ErrHeld      = errors.New("another program has the socket open")
	ErrNotSocket = errors.New("there is a file that is no socket")
	ErrPath      = errors.New("not a usable path for a socket")
)

// Listener is a socket that accepts connections. Pass its UnixListener to code that needs that type, but close the Listener:
// only that removes the file.
type Listener struct {
	*net.UnixListener
	at     *net.UnixAddr
	remove func() error
}

// Addr returns the path that was given to Listen.
func (l *Listener) Addr() net.Addr { return l.at }

// Close closes the socket and removes its file, unless another file is at the path by now.
func (l *Listener) Close() error { return errors.Join(l.remove(), l.UnixListener.Close()) }

// PacketConn is a datagram socket. Close the PacketConn and not its UnixConn, as only that removes the file.
type PacketConn struct {
	*net.UnixConn
	at     *net.UnixAddr
	remove func() error
}

// LocalAddr returns the path that was given to ListenPacket.
func (c *PacketConn) LocalAddr() net.Addr { return c.at }

// Close closes the socket and removes its file, unless another file is at the path by now.
func (c *PacketConn) Close() error { return errors.Join(c.remove(), c.UnixConn.Close()) }

// config makes sockets that only their owner can open.
var config = net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
	var err error
	return errors.Join(c.Control(func(fd uintptr) { err = own(int(fd)) }), err)
}}

// Listen makes a socket for connections at path. If a killed program left a socket there, Listen replaces it.
//
// The error wraps ErrHeld if another program has a socket open at path, ErrNotSocket if some other file is there, and ErrPath if
// path is empty, longer than MaxPath, or not the path of a file.
func Listen(path string) (*Listener, error) {
	l := &Listener{at: &net.UnixAddr{Name: path, Net: "unix"}}
	var err error
	l.remove, err = take(path, func(at string) error {
		made, err := config.Listen(context.Background(), "unix", at)
		if err != nil {
			return err
		}
		l.UnixListener = made.(*net.UnixListener)
		l.SetUnlinkOnClose(false) // Go would remove any file that is at the path
		return nil
	})
	if err != nil {
		if l.UnixListener != nil {
			l.UnixListener.Close()
		}
		return nil, err
	}
	return l, nil
}

// ListenPacket makes a datagram socket at path, by the same rules and with the same errors as Listen.
//
// Only on Linux does the receiver of a datagram see path as the sender's address. Other systems report a temporary path.
func ListenPacket(path string) (*PacketConn, error) {
	c := &PacketConn{at: &net.UnixAddr{Name: path, Net: "unixgram"}}
	var err error
	c.remove, err = take(path, func(at string) error {
		made, err := config.ListenPacket(context.Background(), "unixgram", at)
		if err != nil {
			return err
		}
		c.UnixConn = made.(*net.UnixConn)
		return nil
	})
	if err != nil {
		if c.UnixConn != nil {
			c.UnixConn.Close()
		}
		return nil, err
	}
	return c, nil
}

// Bind binds fd to path, by the same rules and with the same errors as Listen. It is for a program that makes the socket itself
// and works with its descriptor, for example because it needs blocking calls. The descriptor must be of the family AF_UNIX.
//
// Call remove before closing fd. It removes the socket's file, unless another file is at the path by now. Once fd is closed, the
// file of a new socket can look the same.
//
// Only on Linux does the receiver of a datagram see path as the sender's address. Other systems report a temporary path.
func Bind(fd int, path string) (remove func() error, err error) {
	if err := own(fd); err != nil {
		return nil, os.NewSyscallError("fchmod", err)
	}
	return take(path, func(at string) error {
		return os.NewSyscallError("bind", syscall.Bind(fd, &syscall.SockaddrUnix{Name: at}))
	})
}

// Free reports whether a socket can be made at path: the path is a usable one in a directory that is there, and nothing is at it,
// or a socket that no program has open.
func Free(path string) bool {
	if usable(path) != nil || look(path) != nil {
		return false
	}
	in, err := os.Stat(filepath.Dir(path))
	return err == nil && in.IsDir()
}

// Served reports whether a running program has a socket for connections at path. The program does not notice the question. A
// socket that is bound but does not listen yet counts too.
func Served(path string) bool { return errors.Is(probe(path), syscall.EPROTOTYPE) }

// probe connects a datagram socket to path, which the program there does not notice. A socket for connections refuses it with
// EPROTOTYPE if a program has it open.
func probe(path string) error {
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err == nil {
		c.Close()
	}
	return err
}

// look returns the reason why no socket can be made at path, or nil.
func look(path string) error {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case fi.Mode().Type() != fs.ModeSocket:
		return fmt.Errorf("%s: %w", path, ErrNotSocket)
	}
	switch err := probe(path); {
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, fs.ErrNotExist):
		return nil
	// EPERM comes from a datagram socket that is connected to somebody else.
	case err == nil, errors.Is(err, syscall.EPROTOTYPE), errors.Is(err, syscall.EPERM):
		return fmt.Errorf("%s: %w", path, ErrHeld)
	default:
		return err
	}
}

// usable returns the reason why path can be that of no socket, whatever is there, or nil.
func usable(path string) error {
	switch {
	// Linux takes a path that is empty or begins with @ or a NUL for a name that is no file, and that every user can open.
	case path == "", path[0] == '@', strings.ContainsRune(path, 0), path[len(path)-1] == '/':
		return fmt.Errorf("%q: %w", path, ErrPath)
	case len(path) > MaxPath:
		return tooLong(path, MaxPath)
	}
	return nil
}

func take(path string, bind func(at string) error) (remove func() error, err error) {
	if err := usable(path); err != nil {
		return nil, err
	}
	release, err := lock(path)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := look(path); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := place(path, bind); err != nil {
		return nil, err
	}
	made, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	return sync.OnceValue(func() error {
		if now, err := os.Lstat(path); err != nil || !os.SameFile(now, made) {
			return nil
		}
		return os.Remove(path)
	}), nil
}

func tooLong(path string, most int) error {
	return fmt.Errorf("%s: %w: it has %d bytes, and may have %d", path, ErrPath, len(path), most)
}

// The lock is held only while a socket is made. If it stays longer, its holder was probably stopped, and lock gives up.
const (
	lockWait = time.Second
	lockPoll = 10 * time.Millisecond
)

// inPlaceOf is err, of a file beside path, told of path: nobody who gave path knows of that file.
func inPlaceOf(path string, err error) error {
	if e, ok := errors.AsType[*fs.PathError](err); ok {
		err = e.Err
	}
	return &os.PathError{Op: "listen", Path: path, Err: err}
}

// lock lets one program at a time make a socket at path. Without it, two programs could both find an abandoned socket, and the
// second would remove the one that the first has just made. Also, a new socket's file looks abandoned for an instant.
//
// The lock is on a file beside the socket. A socket itself cannot be opened, and another program may hold the lock of the
// directory for as long as it runs.
func lock(path string) (release func(), err error) {
	name := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".lock")
	clk := clock.Real() // because it waits for another process
	over := clk.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, inPlaceOf(path, err)
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil && isAt(f, name) {
			return func() {
				os.Remove(name) // while it is still locked. isAt notices
				f.Close()
			}, nil
		}
		f.Close()
		switch {
		case err != nil && !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR):
			return nil, &os.PathError{Op: "listen", Path: path, Err: err}
		case !clk.Now().Before(over):
			return nil, fmt.Errorf("%s: %w: it is making the socket just now", path, ErrHeld)
		case err != nil:
			<-clk.After(lockPoll)
		}
	}
}

// isAt reports whether f is still the file of that name. The previous holder of the lock may have removed it after f was opened,
// and another program may have locked a new file since.
func isAt(f *os.File, name string) bool {
	mine, err := f.Stat()
	if err != nil {
		return false
	}
	now, err := os.Lstat(name)
	return err == nil && os.SameFile(mine, now)
}
