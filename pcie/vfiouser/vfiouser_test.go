// SPDX-License-Identifier: BSD-3-Clause

package vfiouser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/net/unixsocket"
	"github.com/sineferro/libhootl/pcie/configspace"
	"github.com/sineferro/libhootl/testing/isolate"
)

// fake is a function with one BAR and a queue of work that a write to the BAR fills.
type fake struct {
	mu       sync.Mutex
	host     *Host
	did      []string
	bar      []byte
	pending  int
	master   bool
	stopped  bool
	locked   bool
	loadFail bool
	saveFail bool
	saves    []byte // instead of the BAR
	unlocked func() // called as the lock is free again, if it is there
	detached chan struct{}
	during   func() // a read, if there is anything to do then
}

// hold guards the fake, for the race detector does not see that a socket orders its two ends.
func (f *fake) hold(what ...string) func() {
	f.mu.Lock()
	f.did = append(f.did, what...)
	return f.mu.Unlock
}

func (f *fake) history() string {
	defer f.hold()()
	return strings.Join(f.did, " ")
}

func (f *fake) machine() *Host {
	defer f.hold()()
	return f.host
}

func (f *fake) Lock() {
	defer f.hold()()
	f.locked = true
}

func (f *fake) Unlock() {
	unlock := f.hold()
	f.locked = false
	then := f.unlocked
	unlock()
	if then != nil {
		then()
	}
}

const fakeVersion = 7

func (f *fake) StateVersion() uint32 { return fakeVersion }

func (f *fake) StateSize() uint64 { return 12345 }

func (f *fake) OnReset(bus bool) { defer f.hold(fmt.Sprintf("reset(bus:%t)", bus))() }

func (f *fake) OnMaster(may bool) {
	defer f.hold()()
	f.master = may
}

func (f *fake) ReadBAR(_ int, offset uint64, p []byte) {
	defer f.hold()()
	if f.during != nil {
		f.during()
	}
	copy(p, f.bar[offset:])
}

func (f *fake) WriteBAR(_ int, offset uint64, p []byte) {
	defer f.hold()()
	copy(f.bar[offset:], p)
	f.pending++
}

func (f *fake) OnAttach(h *Host) {
	defer f.hold("attach")()
	f.host = h
}

func (f *fake) OnDetach() {
	defer f.hold("detach")()
	f.detached <- struct{}{}
}

func (f *fake) Quiesce() {
	defer f.hold("quiesce")()
	if f.stopped {
		f.did = append(f.did, "again")
	}
	f.pending, f.stopped = 0, true
}

func (f *fake) Resume() {
	defer f.hold("resume")()
	f.stopped = false
}

func (f *fake) Save() ([]byte, error) {
	defer f.hold("save")()
	if f.pending != 0 || !f.stopped || !f.locked {
		return nil, errors.New("saved with work left, or without the lock")
	}
	if f.saveFail {
		return nil, errors.New("it cannot be saved")
	}
	if f.saves != nil {
		return f.saves, nil
	}
	return slices.Clone(f.bar), nil
}

func (f *fake) Load(b []byte) error {
	defer f.hold("load")()
	if f.loadFail || !f.stopped || !f.locked {
		return errors.New("bad state, or a bad moment")
	}
	copy(f.bar, b)
	return nil
}

var theFake = configspace.Description{Vendor: 0x1234, Vectors: 4, Pending: configspace.Place{Offset: 64},
	BARs: []configspace.BAR{{Size: 4096}}, Speed: 5, Width: 16}

// function puts a function in front of the fake.
func (f *fake) function() *Function {
	is := theFake
	is.BARs = []configspace.BAR{{Size: uint64(max(len(f.bar), 4096))}}
	return NewFunction(is, f)
}

// anew is what a device has when a machine attaches.
const anew = "attach quiesce reset(bus:true) resume"

type client struct {
	t    *testing.T
	c    *net.UnixConn
	path string
	dev  *fake
	id   uint16

	end    func() // of the server
	served chan error
}

func start(t *testing.T) *client {
	t.Helper()
	dev := &fake{bar: make([]byte, 4096), detached: make(chan struct{}, 8)}
	k := startWith(t, dev.function())
	k.dev = dev
	return k
}

func startWith(t *testing.T, f *Function) *client {
	t.Helper()
	path := filepath.Join(isolate.SocketDir(t), "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	return startAt(t, path, l, f)
}

// startAt is startWith at a socket that the test has made.
func startAt(t *testing.T, path string, l Listener, f *Function) *client {
	t.Helper()
	ctx, end := context.WithCancel(context.Background())
	k := &client{t: t, path: path, end: end, served: make(chan error, 1)}
	go func() { defer close(k.served); k.served <- Serve(ctx, l, f, quiet) }()
	k.dial()
	t.Cleanup(func() { end(); k.c.Close(); <-k.served })
	return k
}

var quiet = slog.New(slog.DiscardHandler)

func (k *client) dial() {
	k.t.Helper()
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: k.path, Net: "unix"})
	if err != nil {
		k.t.Fatal(err)
	}
	k.c = c
}

func (k *client) greet() *client {
	k.t.Helper()
	if _, errno := k.call(cmdVersion, []byte{0, 0, 1, 0, '{', '}', 0}); errno != 0 {
		k.t.Fatal(errno)
	}
	return k
}

func frame(id, command uint16, size, flags uint32, body []byte) []byte {
	b := le.AppendUint16(le.AppendUint16(nil, id), command)
	return append(append(b, pack(size, flags, 0)...), body...)
}

func (k *client) post(command uint16, flags uint32, body []byte, fds ...int) {
	k.t.Helper()
	k.id++
	var rights []byte
	if len(fds) > 0 {
		rights = syscall.UnixRights(fds...)
	}
	b := frame(k.id, command, uint32(16+len(body)), flags, body)
	n, _, err := k.c.WriteMsgUnix(b, rights, nil)
	if err == nil && n < len(b) {
		_, err = k.c.Write(b[n:])
	}
	if err != nil {
		k.t.Fatal(err)
	}
}

func (k *client) call(command uint16, body []byte, fds ...int) ([]byte, syscall.Errno) {
	k.t.Helper()
	k.post(command, 0, body, fds...)
	m, err := receive(k.c)
	if err != nil {
		k.t.Fatal(err)
	}
	if m.id != k.id || m.command != command || m.flags&typeMask != typeReply {
		k.t.Fatalf("reply %+v to %d", m, k.id)
	}
	return m.body, syscall.Errno(m.errno)
}

func (k *client) want(errno syscall.Errno, command uint16, body []byte, fds ...int) []byte {
	k.t.Helper()
	got, e := k.call(command, body, fds...)
	if e != errno {
		k.t.Fatalf("command %d: %v, want %v", command, e, errno)
	}
	return got
}

// gone checks that the server has hung up.
func (k *client) gone() {
	k.t.Helper()
	if m, err := receive(k.c); err == nil {
		k.t.Fatalf("still served: %+v", m)
	}
	if k.dev.history() != "" { // it was attached
		<-k.dev.detached
	}
}

func access(offset uint64, region, count uint32, data ...byte) []byte {
	return append(append(le.AppendUint64(nil, offset), pack(region, count)...), data...)
}

func TestFrames(t *testing.T) {
	for name, raw := range map[string][]byte{
		"size below the header":  frame(1, cmdVersion, 15, 0, nil),
		"size above the limit":   frame(1, cmdVersion, maxMessage+1, 0, nil),
		"a reply to nothing":     frame(1, cmdVersion, 16, typeReply, nil),
		"command before version": frame(1, cmdDeviceInfo, 16, 0, nil),
		"another major version":  frame(1, cmdVersion, 20, 0, []byte{1, 0, 0, 0}),
		"version cut short":      frame(1, cmdVersion, 18, 0, []byte{0, 0}),
	} {
		t.Run(name, func(t *testing.T) {
			k := start(t)
			if _, err := k.c.Write(raw); err != nil {
				t.Fatal(err)
			}
			k.gone()
		})
	}
	t.Run("a second version", func(t *testing.T) {
		k := start(t).greet()
		k.post(cmdVersion, 0, []byte{0, 0, 1, 0})
		k.gone()
	})
	t.Run("cut in the middle, and the next client is served", func(t *testing.T) {
		k := start(t)
		if _, err := k.c.Write(frame(1, cmdVersion, 40, 0, []byte{0})); err != nil {
			t.Fatal(err)
		}
		k.c.Close()
		k.dial()
		if k.greet(); k.dev.history() != anew {
			t.Errorf("after a client without a version the device had %q", k.dev.history())
		}
	})
	t.Run("too many descriptors, a few with each part", func(t *testing.T) {
		k := start(t).greet()
		m := frame(1, cmdDMAMap, 48, 0, dma(0, 4096, 0, 3))
		f := int(memory(t, 4096).Fd())
		for _, part := range [][]byte{m[:headerSize], m[headerSize:]} {
			if _, _, err := k.c.WriteMsgUnix(part, syscall.UnixRights(slices.Repeat([]int{f}, maxFDs-1)...), nil); err != nil {
				t.Fatal(err)
			}
		}
		k.gone()
	})
	t.Run("largest message", func(t *testing.T) {
		k := start(t).greet()
		k.want(syscall.EINVAL, cmdRegionWrite, make([]byte, maxMessage-16))
	})
}

// A client that is told of no limit takes one of its own, and is cut off once it sends more than there is room for.
// The other tests have the client pack and count as the server does. This one has the bytes that QEMU sends and waits for.
func TestBytes(t *testing.T) {
	k := start(t)
	talk := func(send, want string) {
		t.Helper()
		if _, err := k.c.Write([]byte(send)); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(want))
		if _, err := io.ReadFull(k.c, got); err != nil || string(got) != want {
			t.Fatalf("to %x comes %x, not %x: %v", send, got, want, err)
		}
	}
	k.post(1, 0, []byte{0, 0, 1, 0}) // the version, whose answer has names for its numbers
	if m, err := receive(k.c); err != nil || m.command != 1 {
		t.Fatalf("%+v, %v", m, err)
	}
	const none, answer, refused = "\x00\x00\x00\x00", "\x01\x00\x00\x00", "\x21\x00\x00\x00"
	const place = "\xfe\x0f\x00\x00\x00\x00\x00\x00" + "\x00\x00\x00\x00" + "\x02\x00\x00\x00" // two bytes at 0xffe of region 0
	const about = "\x10\x00\x00\x00" + none + none + none
	talk("\x02\x01\x04\x00\x20\x00\x00\x00"+none+none+about,
		"\x02\x01\x04\x00\x20\x00\x00\x00"+answer+none+"\x10\x00\x00\x00\x03\x00\x00\x00\x09\x00\x00\x00\x05\x00\x00\x00")
	talk("\x03\x01\x0a\x00\x22\x00\x00\x00"+none+none+place+"\xab\xcd",
		"\x03\x01\x0a\x00\x20\x00\x00\x00"+answer+none+place)
	talk("\x04\x01\x09\x00\x20\x00\x00\x00"+none+none+place,
		"\x04\x01\x09\x00\x22\x00\x00\x00"+answer+none+place+"\xab\xcd")
	talk("\x05\x01\x63\x00\x10\x00\x00\x00"+none+none,
		"\x05\x01\x63\x00\x10\x00\x00\x00"+refused+"\x16\x00\x00\x00")
}

// The commands are those of the vfio-user specification, and the rest is linux/vfio.h's.
func TestNumbers(t *testing.T) {
	for name, c := range map[string]struct{ is, want int }{
		"version": {cmdVersion, 1}, "map": {cmdDMAMap, 2}, "unmap": {cmdDMAUnmap, 3}, "device info": {cmdDeviceInfo, 4},
		"region info": {cmdRegionInfo, 5}, "interrupt info": {cmdIRQInfo, 7}, "set interrupts": {cmdSetIRQs, 8},
		"read": {cmdRegionRead, 9}, "write": {cmdRegionWrite, 10}, "reset": {cmdDeviceReset, 13},
		"feature": {cmdDeviceFeature, 16}, "read a state": {cmdMigrationRead, 17}, "write a state": {cmdMigrationWrite, 18},
		"migration": {featureMigration, 1}, "state": {featureState, 2}, "size of a state": {featureSize, 9},
		"get": {featureGet, 1 << 16}, "set": {featureSet, 1 << 17}, "ask": {featureAsk, 1 << 18},
		"error": {stateError, 0}, "stop": {stateStop, 1}, "running": {stateRunning, 2}, "stop and copy": {stateStopCopy, 3},
		"resuming": {stateResuming, 4}, "peer to peer": {stateP2P, 5},
	} {
		if c.is != c.want {
			t.Errorf("%s is %d, not %d", name, c.is, c.want)
		}
	}
}

func TestLimitsAreTold(t *testing.T) {
	got := start(t).want(0, cmdVersion, []byte{0, 0, 1, 0, '{', '}', 0})
	var limits struct{ Capabilities map[string]int }
	if err := json.Unmarshal(bytes.TrimSuffix(got[4:], []byte{0}), &limits); err != nil || got[len(got)-1] != 0 {
		t.Fatalf("%q, %v", got, err)
	}
	want := map[string]int{"max_msg_fds": 8, "max_data_xfer_size": 65536, "max_dma_maps": 1024, "pgsizes": 4096}
	if !maps.Equal(limits.Capabilities, want) {
		t.Error(limits.Capabilities)
	}
}

func TestOneClientAtATime(t *testing.T) {
	k := start(t).greet()
	first := k.c
	k.dial()
	second := k.c
	k.post(cmdVersion, 0, []byte{0, 0, 1, 0})
	k.c = first
	k.want(0, cmdDeviceInfo, pack(16, 0, 0, 0))
	if got := k.dev.history(); got != anew {
		t.Fatalf("two at once: %s", got)
	}
	first.Close()
	k.c = second
	if _, err := receive(k.c); err != nil {
		t.Fatal(err)
	}
	if got := k.dev.history(); got != anew+" detach "+anew {
		t.Fatal(got)
	}
}

// A socket of unixsocket is served as it is, and Serve closes it, which removes its file.
func TestServeUnixsocket(t *testing.T) {
	path := filepath.Join(isolate.SocketDir(t), "s")
	l, err := unixsocket.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	k := startAt(t, path, l, Plain(configspace.Description{Vendor: 0x1234}))
	k.greet()
	k.end()
	if _, err := io.Copy(io.Discard, k.c); err != nil {
		t.Error("no end of file:", err)
	}
	k.c.Close()
	if err := <-k.served; err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("the socket's file is still there:", err)
	}
}

// scarce is a listener that gives errors, and then has no client until it is closed.
type scarce struct {
	errs   []error
	closed chan struct{}
	close  func()
}

func scarceOf(errs ...error) *scarce {
	l := &scarce{errs: errs, closed: make(chan struct{})}
	l.close = sync.OnceFunc(func() { close(l.closed) })
	return l
}

func (l *scarce) Close() error {
	l.close()
	return nil
}

func (l *scarce) AcceptUnix() (*net.UnixConn, error) {
	if len(l.errs) == 0 {
		<-l.closed
		return nil, net.ErrClosed
	}
	err := l.errs[0]
	l.errs = l.errs[1:]
	return nil, &net.OpError{Op: "accept", Err: os.NewSyscallError("accept4", err)}
}

// closing tells when it has closed.
type closing struct {
	*net.UnixListener
	closed chan struct{}
}

func (c closing) Close() error {
	defer func() { c.closed <- struct{}{} }()
	return c.UnixListener.Close()
}

func isClosed(l *scarce) bool {
	select {
	case <-l.closed:
		return true
	default:
		return false
	}
}

func TestServeOutlastsAShortage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, end := context.WithCancel(t.Context())
		l := scarceOf(syscall.EMFILE, syscall.ENFILE, syscall.ENOBUFS, syscall.ENOMEM)
		served, begun := make(chan error, 1), time.Now()
		var said bytes.Buffer
		go func() {
			served <- Serve(ctx, l, Plain(configspace.Description{}), slog.New(slog.NewTextHandler(&said, nil)))
		}()
		time.Sleep((5 + 10 + 20 + 40) * time.Millisecond)
		synctest.Wait()
		if len(l.errs) != 0 || isClosed(l) || strings.Count(said.String(), "level=WARN") != 4 {
			t.Errorf("after %v %d errors are left, and the log has %s", time.Since(begun), len(l.errs), &said)
		}
		end()
		if err := <-served; err != nil || !isClosed(l) {
			t.Errorf("Serve ends with %v, and closed the listener: %t", err, isClosed(l))
		}
	})
}

// The wait is no longer than lastWait, and an end of the context cuts it short.
func TestServeWaitsNoLongerThanItMay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, end := context.WithCancel(t.Context())
		l := scarceOf(slices.Repeat([]error{syscall.EMFILE}, 1000)...)
		served := make(chan error, 1)
		go func() { served <- Serve(ctx, l, Plain(configspace.Description{}), nil) }()
		time.Sleep(time.Minute)
		synctest.Wait()
		if left := len(l.errs); left > 1000-60 || left < 1000-70 {
			t.Errorf("in a minute it tried %d times", 1000-left)
		}
		begun := time.Now()
		end()
		if err := <-served; err != nil || time.Since(begun) != 0 {
			t.Errorf("Serve ends with %v after %v", err, time.Since(begun))
		}
	})
}

func TestServeEndsWithAnyOtherError(t *testing.T) {
	l := scarceOf(syscall.EINVAL)
	if err := Serve(t.Context(), l, Plain(configspace.Description{}), nil); !errors.Is(err, syscall.EINVAL) || !isClosed(l) {
		t.Errorf("Serve ends with %v, and closed the listener: %t", err, isClosed(l))
	}
	if err := Serve(t.Context(), l, Plain(configspace.Description{}), nil); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Serve ends with %v at a listener that is closed", err)
	}
}

// Whoever knocks after the end is refused, also while the last client is still let go.
func TestServeClosesTheListenerAtOnce(t *testing.T) {
	leaveFor(t, time.Hour)
	path := filepath.Join(isolate.SocketDir(t), "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	c := closing{l, make(chan struct{}, 2)}
	dev := &fake{bar: make([]byte, 4096), detached: make(chan struct{}, 1)}
	k := startAt(t, path, c, dev.function()).greet()
	k.dev = dev
	k.end()
	<-c.closed
	if c, err := net.Dial("unix", k.path); err == nil {
		c.Close()
		t.Error("the socket still takes clients")
	}
	k.ended()
}

func TestInformation(t *testing.T) {
	k := start(t).greet()
	if got := k.want(0, cmdDeviceInfo, pack(16, 0, 0, 0)); !bytes.Equal(got, pack(16, 3, 9, 5)) {
		t.Error(got)
	}
	if got := k.want(0, cmdRegionInfo, pack(32, 0, 7, 0, 0, 0, 0, 0)); !bytes.Equal(got, pack(32, 3, 7, 0, 4096, 0, 0, 0)) {
		t.Error(got)
	}
	if got := k.want(0, cmdRegionInfo, pack(32, 0, 1)); !bytes.Equal(got, pack(32, 0, 1, 0, 0, 0, 0, 0)) {
		t.Error(got)
	}
	if got := k.want(0, cmdIRQInfo, pack(16, 0, 2, 0)); !bytes.Equal(got, pack(16, 1, 2, 4)) {
		t.Error(got)
	}
	if got := k.want(0, cmdIRQInfo, pack(16, 0, 1, 0)); !bytes.Equal(got, pack(16, 1, 1, 0)) {
		t.Error(got)
	}
	k.want(syscall.EINVAL, cmdRegionInfo, pack(32, 0, 9))
	k.want(syscall.EINVAL, cmdRegionInfo, pack(32, 0))
	k.want(syscall.EINVAL, cmdIRQInfo, pack(16, 0, 5))
	k.want(syscall.EINVAL, 99, nil)
}

func TestRegions(t *testing.T) {
	k := start(t).greet()
	k.want(0, cmdRegionWrite, access(4092, 0, 4, 1, 2, 3, 4))
	if got := k.want(0, cmdRegionRead, access(4094, 0, 2)); !bytes.Equal(got, access(4094, 0, 2, 3, 4)) {
		t.Error(got)
	}
	for name, body := range map[string][]byte{
		"past the end":      access(4093, 0, 4, 1, 2, 3, 4),
		"offset that wraps": access(1<<64-2, 0, 4, 1, 2, 3, 4),
		"no such region":    access(0, 9, 4, 1, 2, 3, 4),
		"region of size 0":  access(0, 1, 4, 1, 2, 3, 4),
		"less data":         access(0, 0, 4, 1, 2, 3),
		"cut short":         access(0, 0, 4)[:15],
	} {
		if _, errno := k.call(cmdRegionWrite, body); errno != syscall.EINVAL {
			t.Errorf("write %s: %v", name, errno)
		}
	}
	k.want(syscall.EINVAL, cmdRegionRead, access(4093, 0, 4))
	k.want(syscall.EINVAL, cmdRegionRead, access(0, 0, MaxTransfer+1))
}

// barred is a device that counts what reaches it.
type barred struct {
	Nothing
	reads, writes int
}

func (b *barred) ReadBAR(int, uint64, []byte)  { b.reads++ }
func (b *barred) WriteBAR(int, uint64, []byte) { b.writes++ }

// An access of no bytes is answered, and the device never hears of it, least of all for a BAR that it does not have.
func TestEmptyAccess(t *testing.T) {
	d := &barred{}
	s := &session{function: NewFunction(configspace.Description{BARs: []configspace.BAR{{Size: 16}}}, d)}
	for _, region := range []uint32{0, 1, 8} {
		for _, write := range []bool{false, true} {
			body := access(0, region, 0)
			if got, errno := s.access(write, body); errno != 0 || !bytes.Equal(got, body) {
				t.Errorf("region %d, a write %t: % x, %v", region, write, got, errno)
			}
		}
	}
	if d.reads+d.writes != 0 {
		t.Errorf("the device had %d reads and %d writes", d.reads, d.writes)
	}
}

func TestPostedWritesAreNotAnswered(t *testing.T) {
	k := start(t).greet()
	k.post(cmdRegionWrite, flagNoReply, access(0, 0, 1, 7))
	k.post(cmdRegionWrite, flagNoReply, access(5000, 0, 1, 7))
	if got := k.want(0, cmdRegionRead, access(0, 0, 1)); got[16] != 7 { // call checks that this is the next reply
		t.Error(got)
	}
}

// TestDescriptorsAreClosed sends the write end of a pipe where the server has no use for it, and waits for the pipe's end.
func TestDescriptorsAreClosed(t *testing.T) {
	for name, send := range map[string]func(k *client, fd int){
		"a command that takes none": func(k *client, fd int) { k.want(0, cmdDeviceInfo, pack(16, 0, 0, 0), fd) },
		"a refused command":         func(k *client, fd int) { k.want(syscall.EINVAL, cmdSetIRQs, irq(36, 2, 9, 1), fd) },
		"too many": func(k *client, fd int) {
			k.post(cmdSetIRQs, 0, irq(36, 2, 0, 4), slices.Repeat([]int{fd}, maxFDs+1)...)
			k.gone()
		},
		"a vector in use at the end": func(k *client, fd int) {
			k.want(0, cmdSetIRQs, irq(36, 2, 0, 1), fd)
			k.c.Close()
		},
	} {
		t.Run(name, func(t *testing.T) {
			var p [2]int
			if err := syscall.Pipe(p[:]); err != nil {
				t.Fatal(err)
			}
			defer syscall.Close(p[0])
			k := start(t).greet()
			send(k, p[1])
			syscall.Close(p[1])
			if n, err := syscall.Read(p[0], make([]byte, 1)); n != 0 || err != nil {
				t.Error(n, err)
			}
		})
	}
}

func TestReset(t *testing.T) {
	k := start(t).greet()
	k.setState(0, stateStopCopy)
	k.want(0, cmdDeviceReset, nil)
	if got := k.dev.history(); got != anew+" quiesce save reset(bus:true) resume" {
		t.Error(got)
	}
	if got := k.state(); got != stateRunning {
		t.Error("state", got)
	}
}

// A client that leaves while the device is stopped does not leave a stopped device to the next one, which is told that it runs.
func TestTheNextClientFindsTheDeviceRunning(t *testing.T) {
	for name, state := range map[string]uint32{"stopped": stateStop, "saving": stateStopCopy, "loading": stateResuming} {
		k := start(t).greet()
		k.setState(0, state)
		k.c.Close()
		<-k.dev.detached
		k.dial()
		k.greet()
		if got := k.state(); got != stateRunning {
			t.Errorf("%s: the next client is told state %d", name, got)
		}
		got := strings.Replace(k.dev.history(), "save ", "", 1)
		if got != anew+" quiesce detach resume "+anew {
			t.Errorf("%s: the device had %q", name, got)
		}
	}
}

// leaveFor has a client get so long at the end.
func leaveFor(t *testing.T, d time.Duration) {
	before := leaveIn
	leaveIn = d
	t.Cleanup(func() { leaveIn = before })
}

// Whoever only tries whether the socket answers gets no function powered on, and does not keep a machine waiting.
func TestASilentClientHasToGo(t *testing.T) {
	before := greetIn
	greetIn = time.Millisecond
	t.Cleanup(func() { greetIn = before })
	leaveFor(t, time.Hour)
	k := start(t)
	if rest, err := io.ReadAll(k.c); err != nil || len(rest) > 0 {
		t.Errorf("it gets % x, %v", rest, err)
	}
	if got := k.dev.history(); got != "" {
		t.Errorf("the device had %q", got)
	}
}

// ended wants the client to come to an end of file, and the server to wait until it has gone. It gives what came before that.
func (k *client) ended() []byte {
	k.t.Helper()
	rest, err := io.ReadAll(k.c)
	if err != nil {
		k.t.Error("no end of file:", err)
	}
	if _, err := k.c.Write([]byte("more")); err != nil {
		k.t.Error("the server has not waited for the client:", err)
	}
	k.c.Close()
	if err := <-k.served; err != nil {
		k.t.Error(err)
	}
	if got := k.dev.history(); got != anew+" detach" {
		k.t.Error(got)
	}
	return rest
}

func TestEnd(t *testing.T) {
	leaveFor(t, time.Hour)
	t.Run("a client that asks nothing", func(t *testing.T) {
		k := start(t).greet()
		k.end()
		if rest := k.ended(); len(rest) > 0 {
			t.Errorf("% x", rest)
		}
	})
	t.Run("half a message", func(t *testing.T) {
		k := start(t).greet()
		if _, err := k.c.Write(frame(9, cmdDeviceReset, 20, 0, nil)); err != nil {
			t.Fatal(err)
		}
		k.end()
		if rest := k.ended(); len(rest) > 0 {
			t.Errorf("% x", rest)
		}
	})
	t.Run("a message in work, and one on its way", func(t *testing.T) {
		k := start(t).greet()
		inWork, on := make(chan struct{}), make(chan struct{})
		unlock := k.dev.hold()
		k.dev.during = func() { close(inWork); <-on }
		unlock()
		k.post(cmdRegionRead, 0, access(0, 0, 1))
		<-inWork
		k.post(cmdDeviceInfo, 0, nil)
		k.end()
		close(on)
		if m, err := receive(k.c); err != nil || m.id != k.id-1 || !bytes.Equal(m.body, access(0, 0, 1, 0)) {
			t.Errorf("%+v, %v", m, err)
		}
		k.ended() // with an answer more, or without
	})
	t.Run("nobody is there", func(t *testing.T) {
		k := start(t).greet()
		k.c.Close()
		<-k.dev.detached
		k.end()
		if err := <-k.served; err != nil {
			t.Error(err)
		}
	})
}

// A client that takes no answer and does not go holds the end up no longer than it may.
func TestEndUnderAnAnswerThatNobodyTakes(t *testing.T) {
	leaveFor(t, time.Millisecond)
	ours, theirs := pair(t)
	defer ours.Close()
	if err := theirs.SetWriteBuffer(1); err != nil { // of which the kernel makes its least
		t.Fatal(err)
	}
	ctx, end := context.WithCancel(t.Context())
	dev := &fake{bar: make([]byte, MaxTransfer), detached: make(chan struct{}, 1), during: end}
	k := &client{t: t, c: ours}
	k.post(cmdVersion, flagNoReply, []byte{0, 0, 1, 0})
	k.post(cmdRegionRead, 0, access(0, 0, MaxTransfer))
	if err := serveClient(ctx, theirs, dev.function(), quiet); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error(err)
	}
	<-dev.detached
}

// The same of a client that asks on and on.
func TestEndUnderAClientThatNeverStops(t *testing.T) {
	leaveFor(t, 10*time.Millisecond)
	k := start(t).greet()
	go io.Copy(io.Discard, k.c)
	asks := make(chan struct{})
	go func() {
		defer close(asks)
		for {
			if _, err := k.c.Write(frame(1, cmdDeviceInfo, 16, 0, nil)); err != nil {
				return
			}
		}
	}()
	k.end()
	if err := <-k.served; err != nil {
		t.Error(err)
	}
	<-asks
}

// pair gives the two ends of a connection.
func pair(t *testing.T) (ours, theirs *net.UnixConn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Skip(err)
	}
	conn := func(fd int) *net.UnixConn {
		file := os.NewFile(uintptr(fd), "")
		defer file.Close()
		c, err := net.FileConn(file)
		if err != nil {
			t.Fatal(err)
		}
		return c.(*net.UnixConn)
	}
	return conn(fds[0]), conn(fds[1])
}

func FuzzServer(f *testing.F) {
	greeting := frame(1, cmdVersion, 22, 0, []byte{0, 0, 1, 0, 0, 0})
	for _, m := range [][]byte{
		frame(2, cmdRegionRead, 32, 0, access(0, 0, 4)),
		frame(2, cmdRegionWrite, 33, 0, access(0, 0, 1, 1)),
		frame(2, cmdRegionWrite, 34, 0, access(0x68, RegionConfig, 2, 0, 0x80)),
		frame(2, cmdDMAMap, 48, 0, dma(0, 4096, 0, 3)),
		frame(2, cmdDMAUnmap, 40, 0, unmap(0, 4096, 0)),
		frame(2, cmdSetIRQs, 36, 0, irq(33, 2, 0, 0)),
		frame(2, cmdDeviceFeature, 32, 0, feature(featureState|featureSet, stateStopCopy, 0)),
		frame(2, cmdDeviceFeature, 32, 0, feature(featureState|featureSet, stateResuming, 0)),
		frame(2, cmdMigrationWrite, 25, 0, append(pack(9, 1), 1)),
		frame(2, cmdMigrationRead, 24, 0, pack(8, 9)),
	} {
		f.Add(append(slices.Clone(greeting), m...))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		ours, theirs := pair(t)
		defer ours.Close()
		dev := &fake{bar: make([]byte, 4096), detached: make(chan struct{}, 1)}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = serveClient(t.Context(), theirs, dev.function(), quiet)
		}()
		go func() { _, _ = io.Copy(io.Discard, ours) }()
		_, _ = ours.Write(raw)
		_ = ours.CloseWrite()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("the server hangs")
		}
	})
}
