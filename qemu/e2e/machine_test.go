// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sineferro/libhootl/qemu/qmp"
)

// failsafe ends what hangs. No test that passes waits for it.
const failsafe = 10 * time.Second

const (
	x86 = "qemu-system-x86_64"
	arm = "qemu-system-arm"
)

// program is the path of one of QEMU's programs.
func program(t testing.TB, name string) string {
	t.Helper()
	dir := os.Getenv("LIBHOOTL_QEMU")
	if dir == "" {
		const why = "LIBHOOTL_QEMU does not name the directory of a QEMU's programs"
		if os.Getenv("LIBHOOTL_E2E") == "required" {
			t.Fatal(why)
		}
		t.Skip(why)
	}
	return filepath.Join(dir, name)
}

// machine is a QEMU whose processor does not run, its monitor, and the qtest stream by which a test works its registers.
type machine struct {
	*qmp.Client
	t      testing.TB
	cmd    *exec.Cmd
	said   bytes.Buffer
	exited chan struct{} // closed once the process has ended

	ask      sync.Mutex // one request of qtest at a time
	requests net.Conn
	answers  chan string // closed as the stream ends

	mu      sync.Mutex
	raised  map[int]bool
	changed chan struct{} // closed, and made anew, as an interrupt changes, and closed for good as the stream ends
	gone    bool
}

// pair is a stream between the test and a program that inherits its other end.
func pair(t testing.TB) (net.Conn, *os.File) {
	t.Helper()
	syscall.ForkLock.RLock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fds[0])
		syscall.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	near, far := os.NewFile(uintptr(fds[0]), "near"), os.NewFile(uintptr(fds[1]), "far")
	defer near.Close()
	conn, err := net.FileConn(near)
	if err != nil {
		t.Fatal(err)
	}
	return conn, far
}

// start runs a QEMU with these arguments until the test ends.
func start(t testing.TB, name string, o qmp.Options, args ...string) *machine {
	t.Helper()
	monitor, theirs := pair(t)
	requests, others := pair(t)
	m := &machine{t: t, exited: make(chan struct{}), requests: requests, answers: make(chan string),
		raised: map[int]bool{}, changed: make(chan struct{})}
	m.cmd = exec.Command(program(t, name), append([]string{"-accel", "qtest", "-display", "none", "-audio", "none",
		"-nodefaults", "-no-user-config",
		"-chardev", "socket,id=monitor,fd=3", "-object", "monitor-qmp,id=qmp,chardev=monitor",
		"-chardev", "socket,id=qtest,fd=4", "-qtest", "chardev:qtest", "-qtest-log", "none"}, args...)...)
	m.cmd.ExtraFiles = []*os.File{theirs, others}
	m.cmd.Stdout, m.cmd.Stderr = &m.said, &m.said
	if err := m.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	theirs.Close()
	others.Close()
	// One that hangs is killed long before the test binary runs out of its time, which would leave it behind.
	kill := time.AfterFunc(failsafe, func() { _ = m.cmd.Process.Kill() })
	go func() {
		_ = m.cmd.Wait()
		close(m.exited)
	}()
	go m.listen()
	t.Cleanup(func() {
		_ = m.cmd.Process.Kill()
		<-m.exited
		if !kill.Stop() {
			t.Error("QEMU hung and was killed")
		}
		requests.Close()
		if m.Client != nil {
			m.Close()
		}
		if t.Failed() {
			t.Logf("QEMU said %q", m.said.String())
		}
	})
	client, err := qmp.New(t.Context(), monitor, o)
	if err != nil {
		t.Fatalf("no monitor: %v", err)
	}
	m.Client = client
	return m
}

// listen reads the qtest stream, where the changes of interrupts come between the answers.
func (m *machine) listen() {
	lines := bufio.NewScanner(m.requests)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		word, n, _ := strings.Cut(strings.TrimPrefix(lines.Text(), "IRQ "), " ")
		if word != "raise" && word != "lower" {
			m.answers <- lines.Text()
			continue
		}
		number, _ := strconv.Atoi(n)
		m.mu.Lock()
		m.raised[number] = word == "raise"
		close(m.changed)
		m.changed = make(chan struct{})
		m.mu.Unlock()
	}
	m.mu.Lock()
	m.gone = true
	close(m.changed)
	m.mu.Unlock()
	close(m.answers)
}

// interrupt waits until interrupt n is raised, and says false if ctx or the machine ended before that.
func (m *machine) interrupt(ctx context.Context, n int) bool {
	for {
		m.mu.Lock()
		raised, changed, gone := m.raised[n], m.changed, m.gone
		m.mu.Unlock()
		if raised || gone {
			return raised
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}

// qtest runs one request. It may be called from any goroutine.
func (m *machine) qtest(format string, args ...any) string {
	m.ask.Lock()
	defer m.ask.Unlock()
	line := fmt.Sprintf(format, args...)
	if _, err := io.WriteString(m.requests, line+"\n"); err != nil {
		m.t.Errorf("qtest %q: %v", line, err)
		return ""
	}
	answer, ok := <-m.answers
	value, fine := strings.CutPrefix(answer, "OK")
	if !ok || !fine {
		m.t.Errorf("qtest %q is answered by %q", line, answer)
	}
	return strings.TrimSpace(value)
}

func (m *machine) number(answer string) uint32 {
	v, err := strconv.ParseUint(answer, 0, 64)
	if err != nil {
		m.t.Errorf("qtest gives %q for a number", answer)
	}
	return uint32(v)
}

func (m *machine) read32(at uint64) uint32     { return m.number(m.qtest("readl %#x", at)) }
func (m *machine) write32(at uint64, v uint32) { m.qtest("writel %#x %#x", at, v) }

func (m *machine) readMemory(at uint64, n int) []byte {
	b, err := hex.DecodeString(strings.TrimPrefix(m.qtest("read %#x %#x", at, n), "0x"))
	if err != nil {
		m.t.Errorf("qtest gives no bytes: %v", err)
	}
	return b
}

func (m *machine) writeMemory(at uint64, b []byte) { m.qtest("write %#x %#x 0x%x", at, len(b), b) }

// must runs a command of the monitor's.
func (m *machine) must(name string, args any) {
	m.t.Helper()
	if err := m.Run(m.t.Context(), name, args); err != nil {
		var no *qmp.Refusal
		errors.As(err, &no)
		m.t.Fatalf("%s: %v %+v", name, err, no)
	}
}

// ends waits until the process has ended, and gives how.
func (m *machine) ends() *os.ProcessState {
	<-m.exited
	return m.cmd.ProcessState
}

// dial connects to a socket that the machine listens at, and returns once it has taken the connection: it takes one that waits
// before it answers its monitor.
func (m *machine) dial(path string) net.Conn {
	m.t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { conn.Close() })
	m.must("query-status", nil)
	return conn
}

// socket is a path that a unix socket's address holds, which one below t.TempDir may not.
func socket(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hootl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "s")
}

// listening is the argument for a socket that the machine listens at.
func listening(id, path string) string {
	return "socket,id=" + id + ",path=" + path + ",server=on,wait=off"
}

// within runs f, whose context ends after failsafe.
func within(t testing.TB) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), failsafe)
	t.Cleanup(cancel)
	return ctx
}
