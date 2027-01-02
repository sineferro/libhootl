// SPDX-License-Identifier: BSD-3-Clause

package tap_test

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/sineferro/libhootl/net/tap"
)

const (
	inside = "LIBHOOTL_TEST_INSIDE"
	// failsafe ends a test that hangs. No test may rely on it.
	failsafe = time.Minute
)

// The test runs itself in a network namespace of its own, where it may make taps.
func TestTap(t *testing.T) {
	if os.Getenv(inside) == "" {
		cmd := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^TestTap$", "-test.v",
			"-test.timeout="+failsafe.String())
		cmd.Env = append(os.Environ(), inside+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
			UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
			GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
		out, err := cmd.CombinedOutput()
		if strings.Contains(string(out), "--- SKIP") || cmd.ProcessState == nil {
			t.Skipf("there are no taps here: %v\n%s", err, out)
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	makeTap(t, "sw1", unix.IFF_TAP, true)
	makeTap(t, "sw2", unix.IFF_TAP, false)
	makeTap(t, "tun1", unix.IFF_TUN, true)
	c, err := tap.Open("sw1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { c.Close() }()
	refusals(t, "Open", func(name string) error { _, err := tap.Open(name); return err }, map[string]refusal{
		"sw1":  {tap.ErrBusy, "another process has the tap sw1"},
		"sw2":  {tap.ErrDown, "the tap sw2 is down"},
		"sw3":  {tap.ErrNone, "there is no tap sw3"},
		"tun1": {tap.ErrOther, "tun1 is no tap of one queue"},
		"lo":   {tap.ErrDown, "the tap lo is down"},
	})
	refusals(t, "Check", tap.Check, map[string]refusal{
		"sw1":  {tap.ErrBusy, "another process has the tap sw1"},
		"sw3":  {tap.ErrNone, "there is no tap sw3"},
		"tun1": {tap.ErrOther, "tun1 is no tap of one queue"},
		"lo":   {tap.ErrOther, "lo is no tap of one queue"},
	})
	// A tap that is down can be had by who brings it up later, and Check does not keep it.
	for range 2 {
		if err := tap.Check("sw2"); err != nil {
			t.Fatal(err)
		}
	}

	// The kernel has the other end, and the test is there by a packet socket.
	protocol := uint16(unix.ETH_P_ALL<<8&0xff00 | unix.ETH_P_ALL>>8)
	far, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW, int(protocol))
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(far)
	sw1, err := net.InterfaceByName("sw1")
	if err != nil {
		t.Fatal(err)
	}
	at := &unix.SockaddrLinklayer{Protocol: protocol, Ifindex: sw1.Index}
	if err := unix.Bind(far, at); err != nil {
		t.Fatal(err)
	}
	to, from := frame('t'), frame('f')
	if _, err := c.Write(to); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 999)
	for n := 0; !bytes.Equal(b[:n], to); {
		if n, _, err = unix.Recvfrom(far, b, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Sendto(far, from, 0, at); err != nil {
		t.Fatal(err)
	}
	for n := 0; !bytes.Equal(b[:n], from); { // the kernel says something of its own too
		if n, err = c.Read(b); err != nil {
			t.Fatal(err)
		}
	}

	carrier(t, "sw1", true)
	c.Close()
	carrier(t, "sw1", false)
	if c, err = tap.Open("sw1"); err != nil {
		t.Fatal(err)
	}
	carrier(t, "sw1", true)
}

type refusal struct {
	is    error
	words string
}

func refusals(t *testing.T, call string, ask func(string) error, want map[string]refusal) {
	t.Helper()
	for name, w := range want {
		if err := ask(name); !errors.Is(err, w.is) || !strings.HasPrefix(err.Error(), w.words) {
			t.Errorf("%s(%s): %v", call, name, err)
		}
	}
}

// frame is an Ethernet frame to all, of a type that no protocol has.
func frame(fill byte) []byte {
	b := bytes.Repeat([]byte{fill}, 60)
	copy(b, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 2, 0, 0, 0, 0, fill, 0x88, 0xb5})
	return b
}

// carrier waits until a tap has a carrier or has none, of which the kernel tells a moment later, and by no event that a test
// can wait on.
func carrier(t *testing.T, name string, want bool) {
	t.Helper()
	for start := time.Now(); ; time.Sleep(time.Millisecond) {
		i, err := net.InterfaceByName(name)
		switch {
		case err != nil:
			t.Fatal(err)
		case i.Flags&net.FlagRunning != 0 == want:
			return
		case time.Since(start) > failsafe:
			t.Fatalf("%s has a carrier: %t", name, !want)
		}
	}
}

// makeTap makes one that stays.
func makeTap(t *testing.T, name string, kind uint16, up bool) {
	t.Helper()
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR, 0)
	if err != nil {
		t.Skip(err)
	}
	defer unix.Close(fd)
	r, err := unix.NewIfreq(name)
	if err != nil {
		t.Fatal(err)
	}
	r.SetUint16(kind | unix.IFF_NO_PI)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, r); err != nil {
		t.Skip(err)
	}
	if err := unix.IoctlSetInt(fd, unix.TUNSETPERSIST, 1); err != nil {
		t.Fatal(err)
	}
	if up {
		r.SetUint16(unix.IFF_UP)
		s, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
		if err == nil {
			err = unix.IoctlIfreq(s, unix.SIOCSIFFLAGS, r)
		}
		if err != nil {
			t.Fatal(fmt.Errorf("%s up: %w", name, err))
		}
		unix.Close(s)
	}
}
