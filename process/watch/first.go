// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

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

// leadsTerminal says whether this process 1 leads a session, and its group has the foreground of the terminal on stdin.
func leadsTerminal() bool {
	session, err := unix.Getsid(0)
	if err != nil || session != 1 {
		return false
	}
	group, err := unix.IoctlGetInt(0, unix.TIOCGPGRP)
	return err == nil && group == 1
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
	handOn := []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2}
	if !signal.Ignored(syscall.SIGHUP) { // as by nohup, which to ask for it would undo, for the program too
		handOn = append(handOn, syscall.SIGHUP)
	}
	signal.Notify(signals, handOn...)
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
	// A terminal signals all of its foreground group, and what process 1 got would reach the program a second time. So the
	// program has the foreground to itself. Only where process 1 leads the session: it then need not give the terminal back,
	// and no shell has job control over the two.
	terminal, waitFor := leadsTerminal(), syscall.WNOHANG
	if terminal {
		c.SysProcAttr = &syscall.SysProcAttr{Foreground: true, Ctty: 0}
		waitFor |= syscall.WUNTRACED
	}
	if err := c.Start(); err != nil {
		if terminal { // the caller goes on as the program, which has to read the terminal
			signal.Ignore(syscall.SIGTTOU)
			_ = unix.IoctlSetPointerInt(0, unix.TIOCSPGRP, 1)
			signal.Reset(syscall.SIGTTOU)
		}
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
			pid, err := syscall.Wait4(-1, &status, waitFor, nil)
			if err == syscall.EINTR {
				continue
			}
			if pid <= 0 {
				break
			}
			if status.Stopped() {
				// Ctrl-Z. Without a group of its own the program would not have stopped, as nobody is there to let it go on.
				if pid == program && status.StopSignal() == syscall.SIGTSTP {
					_ = syscall.Kill(-program, syscall.SIGCONT)
				}
				continue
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
