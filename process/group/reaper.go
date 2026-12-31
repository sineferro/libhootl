// SPDX-License-Identifier: BSD-3-Clause

package group

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
)

// reaperArg is the only argument of a process that is a reaper. It is no variable of the environment, as the program would
// inherit that.
const reaperArg = "--group-reaper"

// called says that this program calls Reaper. One that does not would run itself again and again, each time as itself.
var called atomic.Bool

// Reaper plays the reaper if this process was started as one, and does not return then. Otherwise it does nothing. A program
// that starts others as Reaped calls it before anything else in main, and a test binary does in TestMain.
func Reaper() {
	called.Store(true)
	if len(os.Args) != 2 || os.Args[1] != reaperArg {
		return
	}
	// A reaper kills its own group, so it must not be in one that was there before it.
	if syscall.Getpgrp() != syscall.Getpid() {
		os.Exit(2)
	}
	if _, err := os.Stdout.Write([]byte{0}); err == nil {
		_, _ = io.Copy(io.Discard, os.Stdin) // nothing is ever written: it returns at the end of the pipe
	}
	_ = syscall.Kill(0, syscall.SIGKILL)
	os.Exit(1)
}

// reaper is a process that leads the group of a program. It kills the group once the guard is closed, as it is however the
// calling process ends. As it is in the group itself, the group's ID is nobody else's when it does.
type reaper struct {
	cmd   *exec.Cmd
	guard io.Closer
}

// newReaper returns once the reaper stands guard.
func newReaper() (*reaper, error) {
	if !called.Load() {
		return nil, errors.New("group: a program that starts others as Reaped has to call group.Reaper first in its main")
	}
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	r := &reaper{cmd: exec.Command(path, reaperArg)} //nolint:gosec // it is this program itself
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	guard, err := r.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	r.guard = guard
	ready, err := r.cmd.StdoutPipe()
	if err != nil {
		guard.Close()
		return nil, err
	}
	if err := r.cmd.Start(); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(ready, make([]byte, 1)); err != nil {
		r.end()
		return nil, fmt.Errorf("group: the reaper did not start (%v): is group.Reaper called first in main?", r.cmd.ProcessState)
	}
	return r, nil
}

func (r *reaper) pid() int { return r.cmd.Process.Pid }

// end ends the reaper, and waits for it, which frees the ID of its group.
func (r *reaper) end() {
	r.guard.Close()
	_ = r.cmd.Process.Kill()
	_ = r.cmd.Wait()
}
