// SPDX-License-Identifier: BSD-3-Clause

package group_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sineferro/libhootl/process/group"
)

const failsafe = 20 * time.Second

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// within fails the test if f never returns.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(failsafe):
		t.Fatalf("%s does not come", what)
	}
}

// held is a pipe whose write end is inherited by a program and everything it starts. Reading it ends when they are all gone.
type held struct {
	r *bufio.Reader
	w *os.File
}

func holds(t *testing.T, cmd *exec.Cmd) *held {
	t.Helper()
	r, w, err := os.Pipe()
	must(t, err)
	t.Cleanup(func() { r.Close(); w.Close() })
	cmd.ExtraFiles = []*os.File{w}
	return &held{bufio.NewReader(r), w}
}

func (h *held) line(t *testing.T, want string) {
	t.Helper()
	within(t, want, func() {
		if line, err := h.r.ReadString('\n'); line != want+"\n" {
			t.Errorf("the program says %q, %v, want %q", line, err, want)
		}
	})
}

func (h *held) ends(t *testing.T) {
	t.Helper()
	within(t, "the end of all that was started", func() {
		if rest, err := io.ReadAll(h.r); len(rest) > 0 || err != nil {
			t.Errorf("there is more: %q, %v", rest, err)
		}
	})
}

func start(t *testing.T, cmd *exec.Cmd, h *held) *group.Group {
	t.Helper()
	g, err := group.Start(cmd, group.Killed)
	must(t, err)
	t.Cleanup(g.Kill)
	if h != nil {
		h.w.Close()
	}
	return g
}

func wait(t *testing.T, g *group.Group) (err error) {
	t.Helper()
	within(t, "the program's end", func() { err = g.Wait() })
	select {
	case <-g.Done():
	default:
		t.Error("it has been waited for, and is not done")
	}
	return err
}

func TestItsOwnEnd(t *testing.T) {
	var out bytes.Buffer
	cmd := exec.Command("sh", "-c", "sleep 1000 & echo text; exit 3")
	cmd.Stdout = &out
	h := holds(t, cmd)
	err := wait(t, start(t, cmd, h))
	h.ends(t)
	if is, _ := errors.AsType[*exec.ExitError](err); is == nil || is.ExitCode() != 3 || cmd.ProcessState.ExitCode() != 3 {
		t.Errorf("it ends with %v", err)
	}
	if out.String() != "text\n" {
		t.Errorf("it wrote %q", out.String())
	}
}

// The child has the output open too. If it were killed only after the wait for the program, that wait would run into WaitDelay.
func TestItsOwnEndIsNotCutShort(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 1000 &")
	cmd.Stderr = &bytes.Buffer{}
	h := holds(t, cmd)
	if err := wait(t, start(t, cmd, h)); err != nil {
		t.Errorf("it ends with %v", err)
	}
	h.ends(t)
}

func TestTheEndOfAContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "sleep 1000 & echo ready >&3; wait")
	h := holds(t, cmd)
	g := start(t, cmd, h)
	h.line(t, "ready")
	cancel()
	h.ends(t)
	if err := wait(t, g); err == nil {
		t.Error("it ends well")
	}
}

func TestKill(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 1000 & echo ready >&3; wait")
	h := holds(t, cmd)
	g := start(t, cmd, h)
	h.line(t, "ready")
	select {
	case <-g.Done():
		t.Fatal("it is done though it runs")
	default:
	}
	g.Kill()
	h.ends(t)
	err := wait(t, g)
	if is, _ := errors.AsType[*exec.ExitError](err); is == nil || is.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Errorf("it ends with %v", err)
	}
	g.Kill()
}

func TestKillAsItEnds(t *testing.T) {
	for range 50 {
		g := start(t, exec.Command("true"), nil)
		var all sync.WaitGroup
		for range 4 {
			all.Go(g.Kill)
		}
		_ = wait(t, g)
		all.Wait()
	}
}

// A Ctrl-C goes to the process group that runs in the terminal.
func TestAGroupOfItsOwn(t *testing.T) {
	cmd := exec.Command("cat")
	in, err := cmd.StdinPipe()
	must(t, err)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pgid: syscall.Getpgrp()}
	g := start(t, cmd, nil)
	if of, err := syscall.Getpgid(cmd.Process.Pid); of != cmd.Process.Pid || err != nil {
		t.Errorf("the group of %d is %d, %v", cmd.Process.Pid, of, err)
	}
	in.Close()
	if err := wait(t, g); err != nil {
		t.Errorf("it ends with %v", err)
	}
}

func TestNoProgram(t *testing.T) {
	if g, err := group.Start(exec.Command("/none"), group.Killed); !errors.Is(err, fs.ErrNotExist) || g != nil {
		t.Errorf("it gives %v, %v", g, err)
	}
}

// A process that has left the group is not killed, and does not block the wait forever.
func TestWhoHasLeft(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), role+"=leaver")
	cmd.Stderr = &bytes.Buffer{}
	h := holds(t, cmd)
	g := start(t, cmd, h)
	line := ""
	within(t, "the number of who has left", func() { line, _ = h.r.ReadString('\n') })
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	must(t, err)
	if err := wait(t, g); !errors.Is(err, exec.ErrWaitDelay) {
		t.Errorf("it ends with %v", err)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Errorf("who has left is gone: %v", err)
	}
	h.ends(t)
}

// role is the environment variable that makes the test binary act as another program.
const role = "GROUP_TEST_ROLE"

var roles = map[string]func() error{
	"leaver": func() error {
		cmd := exec.Command("sleep", "1000")
		cmd.Stderr, cmd.ExtraFiles = os.Stderr, []*os.File{os.NewFile(3, "held")}
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return err
		}
		_, err := fmt.Fprintln(cmd.ExtraFiles[0], cmd.Process.Pid)
		return err
	},
}

func TestMain(m *testing.M) {
	if as := roles[os.Getenv(role)]; as != nil {
		if err := as(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}
