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

func start(t *testing.T, cmd *exec.Cmd, h *held, orphan group.Orphan) *group.Group {
	t.Helper()
	g, err := group.Start(cmd, orphan)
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

// each runs a test for a program that leads its group, and for one whose reaper does.
func each(t *testing.T, test func(*testing.T, group.Orphan)) {
	t.Run("killed", func(t *testing.T) { test(t, group.Killed) })
	t.Run("reaped", func(t *testing.T) { test(t, group.Reaped) })
}

func TestItsOwnEnd(t *testing.T) { each(t, itsOwnEnd) }

func itsOwnEnd(t *testing.T, orphan group.Orphan) {
	var out bytes.Buffer
	cmd := exec.Command("sh", "-c", "sleep 1000 & echo text; exit 3")
	cmd.Stdout = &out
	h := holds(t, cmd)
	err := wait(t, start(t, cmd, h, orphan))
	h.ends(t)
	if is, _ := errors.AsType[*exec.ExitError](err); is == nil || is.ExitCode() != 3 || cmd.ProcessState.ExitCode() != 3 {
		t.Errorf("it ends with %v", err)
	}
	if out.String() != "text\n" {
		t.Errorf("it wrote %q", out.String())
	}
}

// The child has the output open too. If it were killed only after the wait for the program, that wait would run into WaitDelay.
func TestItsOwnEndIsNotCutShort(t *testing.T) { each(t, isNotCutShort) }

func isNotCutShort(t *testing.T, orphan group.Orphan) {
	cmd := exec.Command("sh", "-c", "sleep 1000 &")
	cmd.Stderr = &bytes.Buffer{}
	h := holds(t, cmd)
	if err := wait(t, start(t, cmd, h, orphan)); err != nil {
		t.Errorf("it ends with %v", err)
	}
	h.ends(t)
}

func TestTheEndOfAContext(t *testing.T) { each(t, theEndOfAContext) }

func theEndOfAContext(t *testing.T, orphan group.Orphan) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "sleep 1000 & echo ready >&3; wait")
	h := holds(t, cmd)
	g := start(t, cmd, h, orphan)
	h.line(t, "ready")
	cancel()
	h.ends(t)
	if err := wait(t, g); err == nil {
		t.Error("it ends well")
	}
}

func TestKill(t *testing.T) { each(t, kill) }

func kill(t *testing.T, orphan group.Orphan) {
	cmd := exec.Command("sh", "-c", "sleep 1000 & echo ready >&3; wait")
	h := holds(t, cmd)
	g := start(t, cmd, h, orphan)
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

func TestKillAsItEnds(t *testing.T) { each(t, killAsItEnds) }

func killAsItEnds(t *testing.T, orphan group.Orphan) {
	for range 50 {
		g := start(t, exec.Command("true"), nil, orphan)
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
	g := start(t, cmd, nil, group.Killed)
	if of, err := syscall.Getpgid(cmd.Process.Pid); of != cmd.Process.Pid || err != nil {
		t.Errorf("the group of %d is %d, %v", cmd.Process.Pid, of, err)
	}
	in.Close()
	if err := wait(t, g); err != nil {
		t.Errorf("it ends with %v", err)
	}
}

func TestNoProgram(t *testing.T) {
	each(t, func(t *testing.T, orphan group.Orphan) {
		if g, err := group.Start(exec.Command("/none"), orphan); !errors.Is(err, fs.ErrNotExist) || g != nil {
			t.Errorf("it gives %v, %v", g, err)
		}
		if left, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil); err != syscall.ECHILD {
			t.Errorf("a process is left: %d, %v", left, err)
		}
	})
}

// reaped starts a program that has started another, and gives the process of its reaper.
func reaped(t *testing.T) (*group.Group, *held, int) {
	t.Helper()
	cmd := exec.Command("sh", "-c", "sleep 1000 & echo ready >&3; wait")
	h := holds(t, cmd)
	g := start(t, cmd, h, group.Reaped)
	h.line(t, "ready")
	pid, err := syscall.Getpgid(cmd.Process.Pid)
	must(t, err)
	if own := syscall.Getpgrp(); pid == own || pid == cmd.Process.Pid {
		t.Fatalf("the program %d is in the group %d, and this process in %d", cmd.Process.Pid, pid, own)
	}
	return g, h, pid
}

func TestItsReaperEndsWithIt(t *testing.T) {
	g, _, pid := reaped(t)
	g.Kill()
	_ = wait(t, g)
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Errorf("the reaper is there still: %v", err)
	}
}

// Who waits for every child of the calling process takes the end of the program from the group. With a reaper the group still has
// its ID, and what the program has started is killed, before the wait for the output that it has open.
func TestReapedThatSomebodyElseWaitedFor(t *testing.T) {
	for range 20 {
		cmd := exec.Command("sh", "-c", "sleep 1000 & read end; exit 0")
		cmd.Stdout = new(bytes.Buffer)
		let, err := cmd.StdinPipe()
		must(t, err)
		h := holds(t, cmd)
		g := start(t, cmd, h, group.Reaped)
		taken := make(chan error, 1)
		go func() {
			_, err := syscall.Wait4(cmd.Process.Pid, nil, 0, nil)
			taken <- err
		}()
		must(t, let.Close())
		_ = wait(t, g)
		h.ends(t)
		<-taken
	}
}

func TestAReaperThatIsNotThere(t *testing.T) {
	for name, by := range map[string]syscall.Signal{"killed": syscall.SIGKILL, "stopped": syscall.SIGSTOP} {
		t.Run(name, func(t *testing.T) {
			g, h, pid := reaped(t)
			must(t, syscall.Kill(pid, by))
			select {
			case <-g.Done():
				t.Error("the program ended with its reaper")
			case <-time.After(20 * time.Millisecond):
			}
			g.Kill()
			h.ends(t)
			_ = wait(t, g)
		})
	}
}

// itself runs this test binary as another program, which acts by its role, and gives what that wrote to its standard error.
func itself(t *testing.T, as string, args ...string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), role+"="+as)
	var said bytes.Buffer
	cmd.Stderr = &said
	g := start(t, cmd, nil, group.Killed)
	if err := wait(t, g); err == nil {
		t.Errorf("it ends well, and says %q", said.String())
	}
	return said.String()
}

func TestAProgramThatDoesNotCallReaper(t *testing.T) {
	for _, as := range []string{"forgets", "calls late"} {
		if said := itself(t, as); !strings.Contains(said, "group.Reaper") {
			t.Errorf("one that %s is told %q", as, said)
		}
	}
}

// A person may give the argument of a reaper to a program. It must not end the group that it is in then.
func TestAReaperInAGroupOfOthers(t *testing.T) {
	cmd := exec.Command("sh", "-c", `"$0" --group-reaper </dev/null; echo "ended with $?"`, os.Args[0])
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := wait(t, start(t, cmd, nil, group.Killed)); err != nil || out.String() != "ended with 2\n" {
		t.Errorf("it says %q, and ends with %v", out.String(), err)
	}
}

func TestReapedWhoseCallerIsKilled(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), role+"=reaped")
	h := holds(t, cmd)
	must(t, cmd.Start())
	h.w.Close()
	h.line(t, "ready")
	must(t, cmd.Process.Kill())
	_ = cmd.Wait()
	h.ends(t)
}

// A process that has left the group is not killed, and does not block the wait forever.
func TestWhoHasLeft(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), role+"=leaver")
	cmd.Stderr = &bytes.Buffer{}
	h := holds(t, cmd)
	g := start(t, cmd, h, group.Killed)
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
	"reaped": func() error {
		group.Reaper()
		cmd := exec.Command("sh", "-c", "sleep 1000 & echo ready >&3; wait")
		cmd.ExtraFiles = []*os.File{os.NewFile(3, "held")}
		g, err := group.Start(cmd, group.Reaped)
		if err != nil {
			return err
		}
		return g.Wait()
	},
	// The program that is run again answers as a reaper would, so that only the refusal ends the first one badly.
	"forgets": func() error {
		if len(os.Args) > 1 {
			_, err := os.Stdout.Write([]byte{0})
			_, _ = io.Copy(io.Discard, os.Stdin)
			return err
		}
		g, err := group.Start(exec.Command("true"), group.Reaped)
		if err != nil {
			return err
		}
		return g.Wait()
	},
	"calls late": func() error {
		if len(os.Args) > 1 {
			return errors.New("an argument that this program does not have")
		}
		group.Reaper()
		_, err := group.Start(exec.Command("true"), group.Reaped)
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
	group.Reaper()
	os.Exit(m.Run())
}
