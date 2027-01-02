// SPDX-License-Identifier: BSD-3-Clause

// Package qemutest is the fake program that stands in for QEMU in tests of what runs it: the test binary itself, linked
// under a name and run again, which plays a monitor and a console from a script or a recording over the descriptors it is
// passed, as package child passes them, and tells the test what it was asked. Processes are real, so that a start, a kill,
// a loss and a hang are too. The devices that a project's QEMU has, it plays by a Player. A test binary that uses the
// package calls Main first in its TestMain.
package qemutest

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/sineferro/libhootl/testing/isolate"
)

// Options are what a test hears of a Program's processes. The zero value works.
type Options struct {
	// Started, where set, takes each process in place of Next, before the process may go on.
	Started func(*Proc)
	// Heard is given each line of a Player's Fake.Say, in order, before Proc.Heard returns. It must not wait for the fake.
	Heard func(*Proc, json.RawMessage)
}

// Program is a fake program on disk, and the processes it has run.
type Program struct {
	t     *testing.T
	o     Options
	ln    net.Listener
	Root  string // a short directory of the program's, which a socket's name fits in
	Path  string // the program
	procs chan *Proc
}

// NewProgram makes a fake program that behaves as Conf{} says from its next start, and removes it when t ends.
func NewProgram(t *testing.T, o Options) *Program {
	t.Helper()
	root := isolate.SocketDir(t) // what runs the program may have sockets below it
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := &Program{t: t, o: o, Root: root, Path: filepath.Join(root, "fake"), procs: make(chan *Proc, 64)}
	if err := os.Symlink(self, p.Path); err != nil {
		t.Fatal(err)
	}
	if p.ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.ln.Close() })
	p.Configure(p.Path, Conf{})
	go p.accept()
	return p
}

// Configure sets how the program at path, which is this one or a rename of it, behaves from its next start.
func (p *Program) Configure(path string, c Conf) {
	p.t.Helper()
	if err := writeConf(path+".json", settings{c, p.ln.Addr().String()}); err != nil {
		p.t.Fatal(err)
	}
}

// Died is the arguments of each start of the program at path that died as its Conf said, in order.
func (p *Program) Died(path string) [][]string {
	p.t.Helper()
	b, err := os.ReadFile(path + ".died")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		p.t.Fatal(err)
	}
	var out [][]string
	for line := range bytes.Lines(b) {
		var args []string
		if err := json.Unmarshal(line, &args); err != nil {
			p.t.Fatal(err)
		}
		out = append(out, args)
	}
	return out
}

func (p *Program) accept() {
	for {
		conn, err := p.ln.Accept()
		if err != nil {
			return
		}
		f, ok := newProc(p.t, conn, p.o.Heard)
		if !ok {
			continue
		}
		p.t.Cleanup(func() {
			_ = syscall.Kill(f.PID, syscall.SIGKILL)
			if f.Stray != 0 {
				_ = syscall.Kill(f.Stray, syscall.SIGKILL)
			}
		})
		// Taken before it may go on, so that whoever it greets has it taken; the test's lines wait behind the go.
		f.wmu.Lock()
		if p.o.Started != nil {
			p.o.Started(f)
		} else {
			p.procs <- f
		}
		f.write(map[string]any{"go": true})
		f.wmu.Unlock()
	}
}

// Next is the next process of the program, waited for.
func (p *Program) Next() *Proc {
	p.t.Helper()
	select {
	case f := <-p.procs:
		return f
	case <-time.After(Failsafe):
		p.t.Fatal("no process started")
		return nil
	}
}
