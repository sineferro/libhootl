// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/sineferro/libhootl/clock"
)

const (
	// watchedVar, behind the name of the program, tells the program that process 1 has started which descriptor leads to the
	// watcher. It is no switch, and that program takes it out at once.
	watchedVar = "WATCHED"
	watchedFD  = 3 // the first of exec.Cmd.ExtraFiles
)

// handed returns the pipe to the watcher that process 1 gave this process, or nil if it did not.
func handed(name string) *os.File {
	which := prefix(name) + watchedVar
	value := os.Getenv(which)
	if err := os.Unsetenv(which); err != nil {
		panic(err) // only for a name that no program has
	}
	if value != strconv.Itoa(watchedFD) || os.Getppid() != 1 {
		return nil
	}
	// What the program starts must not hold the pipe, as its end is the end of the program.
	syscall.CloseOnExec(watchedFD)
	return os.NewFile(watchedFD, "watcher")
}

// first is what process 1 does in place of the program: it starts the watcher and then the program, which is this binary with
// the same arguments, streams and environment, and is an init to them. It returns the code with which to end, or an error if
// the program was not started.
func first(env []string, watched string, clk clock.Clock) (int, error) {
	path, err := os.Executable()
	if err != nil {
		return 0, err
	}
	// Before the start, so that no signal is lost. The ends of children have a channel of their own, as many of them must
	// not push out a signal to hand on.
	children, signals := make(chan os.Signal, 1), make(chan os.Signal, 16)
	defer signal.Stop(children)
	defer signal.Stop(signals)
	signal.Notify(children, syscall.SIGCHLD)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2)
	pipe, watcherPID, err := watcher()
	if err != nil {
		return 0, err
	}
	defer pipe.Close()      // a watcher that gets no program ends at that
	c := exec.Command(path) //nolint:gosec // it is this program itself
	c.Args, c.Env = os.Args, env
	c.Env = append(c.Env, watched+"="+strconv.Itoa(watchedFD))
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	c.ExtraFiles = []*os.File{pipe}
	if err := c.Start(); err != nil {
		return 0, err
	}
	program := c.Process.Pid
	_ = c.Process.Release() // it is waited for below, with all others
	pipe.Close()

	code, over, watching := 0, false, true
	var late <-chan time.Time
	for {
		// Reaped here and signals sent below, so that none goes to another that has got the program's number.
		for {
			var status syscall.WaitStatus
			pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)
			if err == syscall.EINTR {
				continue
			}
			if pid <= 0 {
				break
			}
			switch pid {
			case watcherPID:
				watching = false
			case program:
				over, code = true, status.ExitStatus()
				if status.Signaled() {
					code = 128 + int(status.Signal())
				}
			}
		}
		if over && !watching {
			return code, nil
		}
		if over && late == nil {
			late = clk.After(patience)
		}
		select {
		case <-children:
		case s := <-signals:
			if !over {
				_ = syscall.Kill(program, s.(syscall.Signal))
			}
		case <-late:
			return code, nil
		}
	}
}
