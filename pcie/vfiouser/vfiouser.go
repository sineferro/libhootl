// SPDX-License-Identifier: BSD-3-Clause

// Package vfiouser lets a program emulate a PCI device for a virtual machine that runs in another process, such as QEMU. The two
// talk over a Unix socket, in version 0 of the vfio-user protocol.
//
// To emulate a device, implement Device and pass it to NewFunction, with a description of the PCI function. Serve then answers
// the machine at a socket. The Function handles what all PCI functions have in common, first of all the configuration space. The
// device handles its BARs, resets, and access to the machine's memory. A device that is a Migrator can also be part of a
// snapshot. Plain returns a function that needs no device.
package vfiouser

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/net/listen"
)

// Limits for a client.
const (
	// MaxTransfer is the most data in one message, in bytes. QEMU fails to send a message that does not fit into the socket's
	// buffer, so this has to be small.
	MaxTransfer = 1 << 16
	// MaxState is the most that a saved function can have, in bytes. That includes the state of its device.
	MaxState   = 1 << 28
	maxMessage = MaxTransfer + 256
	maxFDs     = 8
	maxMaps    = 1024
)

// leaveIn limits both steps in which Serve ends a connection: sending the answer that is in progress, and waiting for the client
// to close. QEMU does not close its socket while the machine runs, so Serve then takes this long to end.
var leaveIn = time.Second

// greetIn is how long a client may take to send its version. It has to be shorter than the 5 seconds that QEMU waits for an
// answer, as a machine may be waiting behind that client.
var greetIn = 2 * time.Second

// Regions of a function, by their VFIO index. The index of a BAR is its number, from 0 to 5.
const (
	RegionConfig = 7
	RegionCount  = 9
)

const (
	irqMSIX  = 2
	irqCount = 5
)

const (
	cmdVersion        = 1
	cmdDMAMap         = 2
	cmdDMAUnmap       = 3
	cmdDeviceInfo     = 4
	cmdRegionInfo     = 5
	cmdIRQInfo        = 7
	cmdSetIRQs        = 8
	cmdRegionRead     = 9
	cmdRegionWrite    = 10
	cmdDeviceReset    = 13
	cmdDeviceFeature  = 16
	cmdMigrationRead  = 17
	cmdMigrationWrite = 18
)

const (
	headerSize  = 16
	typeMask    = 0xf
	typeReply   = 1
	flagNoReply = 1 << 4
	flagError   = 1 << 5
)

var le = binary.LittleEndian

type message struct {
	id, command uint16
	flags       uint32
	errno       uint32
	body        []byte
	fds         []int
}

// closeFDs closes the descriptors that no handler has kept.
func (m *message) closeFDs() {
	for _, fd := range m.fds {
		syscall.Close(fd)
	}
	m.fds = nil
}

var (
	errFrame   = errors.New("vfiouser: a message that is no vfio-user")
	errVersion = errors.New("vfiouser: a client of another major version")
	errEnd     = errors.New("vfiouser: the server ends")
	errSilent  = errors.New("vfiouser: a client that does not say its version")
)

// receive reads one message, and never a byte more. The kernel delivers descriptors with the bytes that they were sent with, so a
// longer read could take the descriptors of the next message.
func receive(c *net.UnixConn) (m message, err error) {
	defer func() {
		if err != nil {
			m.closeFDs()
		}
	}()
	header := make([]byte, headerSize)
	if err = m.fill(c, header); err != nil {
		return m, err
	}
	m.id, m.command, m.flags = le.Uint16(header), le.Uint16(header[2:]), le.Uint32(header[8:])
	m.errno = le.Uint32(header[12:])
	size := le.Uint32(header[4:])
	if size < headerSize || size > maxMessage {
		return m, errFrame
	}
	m.body = make([]byte, size-headerSize)
	err = m.fill(c, m.body) // which also adds descriptors to m
	return m, err
}

func (m *message) fill(c *net.UnixConn, p []byte) error {
	control := make([]byte, syscall.CmsgSpace(maxFDs*4))
	for len(p) > 0 {
		n, controlled, flags, _, err := c.ReadMsgUnix(p, control)
		if controlled > 0 {
			parts, err := syscall.ParseSocketControlMessage(control[:controlled])
			if err != nil {
				return errFrame
			}
			for _, part := range parts {
				fds, err := syscall.ParseUnixRights(&part)
				if err != nil {
					return errFrame
				}
				m.fds = append(m.fds, fds...)
			}
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return net.ErrClosed
		}
		if flags&syscall.MSG_CTRUNC != 0 || len(m.fds) > maxFDs {
			return errFrame
		}
		p = p[n:]
	}
	return nil
}

func reply(c *net.UnixConn, m message, body []byte, errno syscall.Errno) error {
	flags := uint32(typeReply)
	if errno != 0 {
		flags, body = flags|flagError, nil
	}
	b := make([]byte, headerSize)
	le.PutUint16(b, m.id)
	le.PutUint16(b[2:], m.command)
	le.PutUint32(b[4:], uint32(headerSize+len(body)))
	le.PutUint32(b[8:], flags)
	le.PutUint32(b[12:], uint32(errno))
	_, err := c.Write(append(b, body...))
	return err
}

// Listener is a Unix socket that takes connections. A *net.UnixListener is one, and so is a *unixsocket.Listener.
type Listener interface {
	// AcceptUnix gives a connection of this type because the client sends file descriptors over it.
	AcceptUnix() (*net.UnixConn, error)
	Close() error
}

// Serve answers the clients of a socket, one after the other. A second client waits until the first has gone. When the context
// ends, Serve lets the current client go and returns nil. Any other end is an error. While the system has too few descriptors or
// too little memory for a new client, Serve logs that and tries again.
//
// A client counts as a machine, for which the function is powered on, only once it has sent its version. One that has not done so
// after 2 seconds has to go, so that it does not keep a machine waiting.
//
// Serve closes the listener in every case, and as soon as the context ends. A nil log drops the messages.
func Serve(ctx context.Context, l Listener, f *Function, log *slog.Logger) error {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	defer l.Close()
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stop()
	scarce := func(why error, wait time.Duration) {
		log.Warn("no client can be accepted for now", "error", why, "again in", wait)
	}
	for {
		c, err := listen.Accept(ctx, l.AcceptUnix, scarce)
		if ctx.Err() != nil {
			if err == nil {
				c.Close()
			}
			return nil
		}
		if err != nil {
			return err
		}
		err = serveClient(ctx, c, f, log)
		log.Info("client gone", "why", err)
	}
}

func in(d time.Duration) time.Time { return clock.Real().Now().Add(d) }

type session struct {
	function *Function
	host     *Host
	log      *slog.Logger

	greeted bool
	state   uint32
	out, in []byte
}

func serveClient(ctx context.Context, c *net.UnixConn, f *Function, log *slog.Logger) error {
	defer c.Close()
	toLeave := leaveIn // which a test may change again while the function below still runs
	_ = c.SetReadDeadline(in(greetIn))
	stop := context.AfterFunc(ctx, func() {
		_ = c.SetReadDeadline(in(0))
		_ = c.SetWriteDeadline(in(toLeave))
	})
	defer stop()
	s := &session{function: f, host: &Host{vectors: map[uint32]int{}}, log: log, state: stateRunning}
	defer s.host.close()
	defer func() {
		if s.greeted {
			f.Detach()
		}
	}()
	for {
		m, err := receive(c)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			leave(c)
			if ctx.Err() == nil {
				return errSilent
			}
			return errEnd
		}
		if err != nil {
			return err
		}
		if m.flags&typeMask != 0 {
			m.closeFDs()
			return errFrame // The server sends no requests, so a reply is an error.
		}
		body, errno, err := s.handle(&m)
		m.closeFDs()
		if err != nil {
			return err
		}
		if m.command == cmdVersion {
			_ = c.SetReadDeadline(time.Time{})
			if ctx.Err() != nil { // its deadline may have been set just before that
				_ = c.SetReadDeadline(in(0))
			}
		}
		if errno != 0 {
			log.Debug("refused", "command", m.command, "errno", errno)
		}
		if m.flags&flagNoReply != 0 {
			continue
		}
		if err := reply(c, m, body, errno); err != nil {
			return err
		}
	}
}

// leave ends a connection in a way that lets the client read an end of file. If the server closed the socket while data from the
// client was still unread, the client's next read would fail with a connection reset, and QEMU aborts on that.
func leave(c *net.UnixConn) {
	_ = c.CloseWrite()
	_ = c.SetReadDeadline(in(leaveIn))
	_, _ = io.Copy(io.Discard, c) // This ends at the deadline, or when the client closes.
}

func (s *session) handle(m *message) ([]byte, syscall.Errno, error) {
	if m.command == cmdVersion {
		body, err := s.version(m.body)
		return body, 0, err
	}
	if !s.greeted {
		return nil, 0, errFrame
	}
	body, errno := s.command(m)
	return body, errno, nil
}

func (s *session) version(b []byte) ([]byte, error) {
	if s.greeted || len(b) < 4 {
		return nil, errFrame
	}
	if major := le.Uint16(b); major != 0 {
		return nil, fmt.Errorf("%w: %d", errVersion, major)
	}
	s.greeted = true
	s.function.Attach(s.host)
	s.log.Info("client attached")
	limits, err := json.Marshal(map[string]any{"capabilities": map[string]any{
		"max_msg_fds": maxFDs, "max_data_xfer_size": MaxTransfer, "max_dma_maps": maxMaps, "pgsizes": 4096,
	}})
	return append(append(make([]byte, 4), limits...), 0), err
}

// words returns the first n 32-bit fields of a body, or false if the body is shorter.
func words(b []byte, n int) ([]uint32, bool) {
	if len(b) < 4*n {
		return nil, false
	}
	w := make([]uint32, n)
	for i := range w {
		w[i] = le.Uint32(b[4*i:])
	}
	return w, true
}

func pack(words ...uint32) []byte {
	var b []byte
	for _, w := range words {
		b = le.AppendUint32(b, w)
	}
	return b
}

func (s *session) command(m *message) ([]byte, syscall.Errno) {
	b := m.body
	switch m.command {
	case cmdDMAMap:
		return nil, s.host.mapMemory(m)
	case cmdDMAUnmap:
		return s.host.unmapMemory(b)
	case cmdDeviceInfo:
		const reset, pci = 1, 2
		return pack(16, reset|pci, RegionCount, irqCount), 0
	case cmdRegionInfo:
		w, ok := words(b, 3)
		if !ok || w[2] >= RegionCount {
			return nil, syscall.EINVAL
		}
		const readWrite = 3
		size, flags := s.function.Regions()[w[2]], uint32(0)
		if size != 0 {
			flags = readWrite
		}
		return le.AppendUint64(le.AppendUint64(pack(32, flags, w[2], 0), size), 0), 0
	case cmdIRQInfo:
		w, ok := words(b, 3)
		if !ok || w[2] >= irqCount {
			return nil, syscall.EINVAL
		}
		const eventFD = 1
		count := uint32(0)
		if w[2] == irqMSIX {
			count = s.function.Vectors()
		}
		return pack(16, eventFD, w[2], count), 0
	case cmdSetIRQs:
		return nil, s.host.setVectors(m, s.function.Vectors())
	case cmdRegionRead, cmdRegionWrite:
		return s.access(m.command == cmdRegionWrite, b)
	case cmdDeviceReset:
		s.function.Reset()
		s.state, s.out, s.in = stateRunning, nil, nil
		return nil, 0
	case cmdDeviceFeature:
		return s.feature(b)
	case cmdMigrationRead:
		return s.readState(b)
	case cmdMigrationWrite:
		return nil, s.writeState(b)
	}
	return nil, syscall.EINVAL
}

func (s *session) access(write bool, b []byte) ([]byte, syscall.Errno) {
	if len(b) < 16 {
		return nil, syscall.EINVAL
	}
	offset, region, count := le.Uint64(b), le.Uint32(b[8:]), le.Uint32(b[12:])
	if region >= RegionCount || count > MaxTransfer {
		return nil, syscall.EINVAL
	}
	if size := s.function.Regions()[region]; offset > size || uint64(count) > size-offset {
		return nil, syscall.EINVAL
	}
	if write {
		if len(b) != 16+int(count) {
			return nil, syscall.EINVAL
		}
		if count > 0 {
			s.function.Write(region, offset, b[16:])
		}
		return b[:16], 0
	}
	out := make([]byte, 16+count)
	copy(out, b[:16])
	if count > 0 { // An empty access fits into a region of size 0, which no device knows.
		s.function.Read(region, offset, out[16:])
	}
	return out, 0
}
