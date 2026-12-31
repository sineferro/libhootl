// SPDX-License-Identifier: BSD-3-Clause

// Package child runs a QEMU as a child of the calling process, and makes sure that it does not outlive that.
//
// The program inherits two streams, so there are no sockets on the disk to clean up: MonitorFD is for its monitor and
// ConsoleFD for its console. Tell QEMU of them in its arguments, for example:
//
//	-chardev socket,id=qmp,fd=3 -object monitor-qmp,id=mon0,chardev=qmp -chardev socket,id=con,fd=4 -serial chardev:con
//
// Start runs the program. Give its Monitor to qmp.New, and call Finish in the end, also if the program has ended by itself.
//
// The program is run by package process/group, so all that it has started ends with it, and a Ctrl-C in the terminal does not
// reach it. If the calling process ends in any way, even by a kill, the program ends too. On Linux the kernel does that, but only
// to the program itself: what QEMU has started runs on, unless its sandbox keeps it from starting anything. On other systems a
// reaper does it, to all of them. So a program that uses this package calls group.Reaper first in its main, and a test binary
// calls it first in TestMain.
package child

import (
	"cmp"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/process/group"
	"github.com/sineferro/libhootl/qemu/qmp"
)

const (
	// MaxStderr is enough of a QEMU's standard error to find out why it did not start. It is for Capped.
	MaxStderr = 8 << 10

	// Sandbox is a value for QEMU's option -sandbox, which only Linux has. It forbids obsolete system calls, new privileges,
	// children, and changes of its own scheduling.
	Sandbox = "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny"

	// MonitorFD and ConsoleFD are the descriptors of the program's two streams, and FilesFD that of the first of Command.Files.
	MonitorFD = 3
	ConsoleFD = 4
	FilesFD   = 5

	// lastWords limits the wait for the rest of a console whose program has ended.
	lastWords = 2 * time.Second
)

// Command is the program to run, and how.
type Command struct {
	Path           string
	Args           []string // without the program's name
	Env            []string // nil for that of the calling process
	Dir            string   // empty for that of the calling process
	Stdout, Stderr io.Writer
	// Files are inherited from FilesFD on. Start takes them over, and closes them.
	Files []*os.File
	// Drain reads the Console of the process to its end, which comes once the program has ended and all that it wrote has been
	// read. Start calls Drain in a goroutine of its own, perhaps before it returns, and Finish waits for it. If Drain is nil,
	// what the program writes there is dropped.
	Drain func(*Process)
	// Reaped has a reaper on Linux too, so that what the program has started also ends if the calling process is killed.
	Reaped bool
}

// Process is a program that Start has started.
type Process struct {
	Monitor net.Conn // the calling process's end of MonitorFD
	Console net.Conn // the same of ConsoleFD, which only Command.Drain reads
	// Theirs is the program's own end of the console, from which one may take back what the guest has not read. It is open until
	// the program has ended.
	Theirs *os.File
	Pid    int

	cmd     *exec.Cmd
	group   *group.Group
	drained chan struct{} // closed once Command.Drain has returned
}

// Start starts the program. After an error nothing of it is left, and Command.Drain is not called.
func Start(c Command) (*Process, error) {
	defer closeAll(c.Files)
	monitor, theirMonitor, err := Pair()
	if err != nil {
		return nil, err
	}
	defer theirMonitor.Close()
	console, theirConsole, err := Pair()
	if err != nil {
		monitor.Close()
		return nil, err
	}
	cmd := exec.Command(c.Path, c.Args...) //nolint:gosec // the caller names the program
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = c.Env, c.Dir, c.Stdout, c.Stderr
	cmd.ExtraFiles = append([]*os.File{theirMonitor, theirConsole}, c.Files...)
	orphan := group.Killed
	if c.Reaped || runtime.GOOS != "linux" {
		orphan = group.Reaped
	}
	g, err := group.Start(cmd, orphan)
	if err != nil {
		monitor.Close()
		console.Close()
		theirConsole.Close()
		return nil, err
	}
	p := &Process{Monitor: monitor, Console: console, Theirs: theirConsole, Pid: cmd.Process.Pid, cmd: cmd, group: g,
		drained: make(chan struct{})}
	drain := c.Drain
	if drain == nil {
		drain = func(p *Process) { _, _ = io.Copy(io.Discard, p.Console) }
	}
	go func() {
		defer close(p.drained)
		drain(p)
	}()
	go func() {
		<-g.Done()
		p.Theirs.Close() // the console ends now for who reads it
	}()
	return p, nil
}

func closeAll(files []*os.File) {
	for _, f := range files {
		f.Close()
	}
}

// Done returns a channel that is closed once the program has ended, whatever ended it, and what it started was killed. Stdout and
// Stderr have all that it wrote then. The monitor and the console may still have something to read.
func (p *Process) Done() <-chan struct{} { return p.group.Done() }

// State is how the program ended. Read it after Done is closed.
func (p *Process) State() *os.ProcessState { return p.cmd.ProcessState }

// Finish ends the program and the client of its monitor, which may be nil, and closes all that the run holds. It returns once the
// client's handler has had its last event, so the handler must not call it. It also waits until Command.Drain has read what the
// program wrote last, for at most 2 seconds on clk, which is the real clock if it is nil. Call it as often as you like
// and from any goroutine.
func (p *Process) Finish(clk clock.Clock, client *qmp.Client) {
	if client != nil {
		client.Close()
	}
	p.group.Kill()
	<-p.Done()
	if client != nil {
		<-client.Done()
	}
	t := cmp.Or(clk, clock.Real()).NewTimer(lastWords)
	defer t.Stop()
	select {
	case <-p.drained:
	case <-t.C():
	}
	p.Monitor.Close()
	p.Console.Close()
}

// Pair returns the two ends of a stream: one for the calling process, and one for a program to inherit.
func Pair() (net.Conn, *os.File, error) {
	syscall.ForkLock.RLock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fds[0])
		syscall.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, err
	}
	ours := os.NewFile(uintptr(fds[0]), "stream")
	defer ours.Close()
	conn, err := net.FileConn(ours)
	if err != nil {
		syscall.Close(fds[1])
		return nil, nil, err
	}
	return conn, os.NewFile(uintptr(fds[1]), "stream"), nil
}

// Quote makes a text safe as a value in an option of QEMU's, such as file= of -drive. A comma would end the value, and is
// written twice.
func Quote(s string) string { return strings.ReplaceAll(s, ",", ",,") }

// Capped returns a writer that passes on the first max bytes to w, holding mu, and drops the rest without an error. So a program
// that writes without end fills no log, and does not wait either.
func Capped(mu *sync.Mutex, w io.Writer, max int) io.Writer { return &capped{mu, w, max} }

type capped struct {
	mu   *sync.Mutex
	w    io.Writer
	left int
}

func (c *capped) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(b)
	b = b[:min(n, c.left)]
	c.left -= len(b)
	if len(b) > 0 {
		_, _ = c.w.Write(b)
	}
	return n, nil
}
