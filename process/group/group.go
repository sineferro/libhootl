// SPDX-License-Identifier: BSD-3-Clause

// Package group runs a program together with everything that the program starts, and ends all of it together.
//
// The program gets a process group of its own. The whole group is killed when the caller calls Kill, and also when the program
// ends by itself. A process that leaves the group, as daemons do, is not killed. A Ctrl-C in the terminal does not reach the
// group.
//
// The package never kills a process that is not its own. A group is addressed by the process ID of its first process. The system
// may reuse that ID as soon as somebody has waited for the process and the group is empty. So this package kills the group first,
// then waits for that process, and never kills afterwards.
//
// What becomes of the program if the calling process itself is killed is the caller's choice: see Orphan.
package group

import (
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"
)

// outputDelay limits the wait for a process that has left the group but still has the program's output open.
const outputDelay = time.Second

// Orphan says what becomes of a program if the calling process ends without having ended it, as when it is killed.
type Orphan int

const (
	// Killed lets Linux kill the program, but not the processes that the program has started. On other systems, all of them keep
	// running.
	Killed Orphan = iota
	// Left lets the program run on. It is for one that notices by itself, for example at the end of its standard input, and
	// then ends in order.
	Left
	// Reaped ends the whole group, on every system. A reaper does it: a small process beside the program, which is the calling
	// program's own binary, run again. So a program that uses this calls Reaper first in its main, or Start fails. If somebody
	// else kills or stops the reaper, Kill still ends the group. Only if the calling process then ends without having done so
	// does the group run on.
	Reaped
)

// Group is a running program and all processes that it has started, except those that have left its process group.
type Group struct {
	id     int
	reaper *reaper // leads the group, or nil if the program does
	done   chan struct{}
	err    error // read it only after done is closed

	mu   sync.Mutex
	over bool // the ID of the group may belong to somebody else by now
}

// Start starts cmd in a process group of its own. orphan says what becomes of it if the calling process is killed.
//
// Start also waits for the program, so the caller must not call cmd.Wait, or wait for every child of its process.
// The caller must not use cmd.StdoutPipe or cmd.StderrPipe either, because the end of the output could be lost: set cmd.Stdout
// and cmd.Stderr to a writer or a file. The caller may read cmd.ProcessState once Done is closed, and may send the program
// itself a signal with cmd.Process.Signal at any time. If cmd comes from exec.CommandContext, the end of the context ends the
// whole group. If cmd.WaitDelay is zero, Start sets it to one second.
//
// If cmd.Stdin is a reader other than an *os.File, Wait returns only after that reader has ended or failed, even if the program
// and WaitDelay are over. For input that may never end, use an *os.File or cmd.StdinPipe.
func Start(cmd *exec.Cmd, orphan Orphan) (*Group, error) {
	w, err := newWatcher()
	if err != nil {
		return nil, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid, cmd.SysProcAttr.Pgid = true, 0
	g := &Group{done: make(chan struct{})}
	switch orphan {
	case Killed:
		tether(cmd.SysProcAttr)
	case Reaped:
		if g.reaper, err = newReaper(); err != nil {
			w.close()
			return nil, err
		}
		g.id = g.reaper.pid()
		cmd.SysProcAttr.Pgid = g.id
	}
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = outputDelay
	}
	started := make(chan error)
	go g.run(cmd, w, started)
	if err := <-started; err != nil {
		return nil, err
	}
	return g, nil
}

// run keeps its thread until the program has ended. Linux kills the program when the thread that started it ends, not when the
// process does.
func (g *Group) run(cmd *exec.Cmd, w watcher, started chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := cmd.Start(); err != nil {
		w.close()
		if g.reaper != nil {
			g.reaper.end()
		}
		started <- err
		return
	}
	if g.reaper == nil {
		g.id = cmd.Process.Pid
	}
	started <- nil
	err := w.ended(cmd.Process.Pid)
	w.close()
	g.mu.Lock()
	if err == nil || g.reaper != nil { // otherwise somebody else has waited for it, and the ID may be reused
		g.kill()
	}
	g.over = true
	g.mu.Unlock()
	g.err = cmd.Wait()
	if g.reaper != nil {
		g.reaper.end()
	}
	close(g.done)
}

// Kill kills the program and its whole group. A process that has moved itself to another process group is not killed, even if it
// is the program itself. Then use cmd.Process.Kill.
//
// Kill does not wait until they are gone. That can take long if a process is inside a system call to a device that does not
// answer. After the program has ended, Kill does nothing.
func (g *Group) Kill() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.over {
		g.kill()
	}
}

// kill requires g.mu.
func (g *Group) kill() {
	_ = syscall.Kill(-g.id, syscall.SIGKILL) // it may have ended just now
}

// Done returns a channel that is closed when the program has ended and its group was killed. No goroutine of this package is left
// then.
func (g *Group) Done() <-chan struct{} { return g.done }

// Wait waits until Done is closed. It returns the same error as exec.Cmd.Wait.
func (g *Group) Wait() error {
	<-g.done
	return g.err
}
