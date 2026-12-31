// SPDX-License-Identifier: BSD-3-Clause

package group_test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/process/group"
)

func init() {
	roles["killed"] = func() error {
		cmd := exec.Command("sh", "-c", "echo ready >&3; exec sleep 1000")
		cmd.ExtraFiles = []*os.File{os.NewFile(3, "held")}
		g, err := group.Start(cmd, group.Killed)
		if err != nil {
			return err
		}
		return g.Wait()
	}
	roles["left"] = func() error {
		cmd := exec.Command("sh", "-c", "echo ready >&3; cat; echo ended in order >&3")
		cmd.ExtraFiles = []*os.File{os.NewFile(3, "held")}
		if _, err := cmd.StdinPipe(); err != nil {
			return err
		}
		g, err := group.Start(cmd, group.Left)
		if err != nil {
			return err
		}
		return g.Wait()
	}
	roles["numbers"] = again
}

func TestItEndsWithThisProcess(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), role+"=killed")
	h := holds(t, cmd)
	must(t, cmd.Start())
	h.w.Close()
	h.line(t, "ready")
	must(t, cmd.Process.Kill())
	_ = cmd.Wait()
	h.ends(t)
}

func TestItIsLeftToEndInOrder(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), role+"=left")
	h := holds(t, cmd)
	must(t, cmd.Start())
	h.w.Close()
	h.line(t, "ready")
	must(t, cmd.Process.Kill())
	_ = cmd.Wait()
	h.line(t, "ended in order")
	h.ends(t)
}

// The thread that called Start may end long before the program does.
func TestItOutlivesTheThreadOfStart(t *testing.T) {
	cmd := exec.Command("cat")
	in, err := cmd.StdinPipe()
	must(t, err)
	r, w, err := os.Pipe()
	must(t, err)
	defer r.Close()
	cmd.Stdout = w
	var g *group.Group
	tid := make(chan int, 1)
	var other func()
	other = func() {
		runtime.LockOSThread() // and never unlocked, so that the thread ends with the goroutine
		if syscall.Gettid() == os.Getpid() {
			defer runtime.UnlockOSThread() // the first thread never ends, so it is kept while another is taken
			taken := make(chan struct{})
			go func() { defer close(taken); other() }()
			<-taken
			return
		}
		g, err = group.Start(cmd, group.Killed)
		tid <- syscall.Gettid()
	}
	go other()
	thread := <-tid
	must(t, err)
	defer g.Kill()
	w.Close()
	within(t, "the end of the thread", func() {
		for syscall.Tgkill(os.Getpid(), thread, 0) == nil {
			runtime.Gosched()
		}
	})
	_, err = io.WriteString(in, "text\n")
	must(t, err)
	if line, err := bufio.NewReader(r).ReadString('\n'); line != "text\n" || err != nil {
		t.Errorf("it answers %q, %v", line, err)
	}
	in.Close()
	if err := wait(t, g); err != nil {
		t.Errorf("it ends with %v", err)
	}
}

// Go rarely moves the goroutine between the start and the wait, and the program then ends with a thread that was idle. As that
// cannot be made to happen, the test asks Go whether it could.
func TestItKeepsItsThread(t *testing.T) {
	g := start(t, exec.Command("sleep", "1000"), nil, group.Killed)
	buf := make([]byte, 1<<20)
	found := false
	for of := range strings.SplitSeq(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if state, _, _ := strings.Cut(of, "\n"); strings.Contains(of, "group.(*Group).run(") {
			found = true
			if !strings.Contains(state, "locked to thread") {
				t.Errorf("the goroutine that started the program may move: %s", state)
			}
		}
	}
	if !found {
		t.Error("no goroutine waits for the program")
	}
	g.Kill()
	_ = wait(t, g)
}

// A new group that gets the ID of one that has ended is not killed. The test runs in a PID namespace of its own, where it can
// choose the next ID. Some systems give a user the namespace and no rights in it, as Ubuntu does by AppArmor.
func TestAnotherOfTheSameNumber(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), role+"=numbers")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID,
		UidMappings: []syscall.SysProcIDMap{{HostID: os.Getuid(), Size: 1}}}
	var said bytes.Buffer
	cmd.Stderr = &said
	if err := cmd.Start(); errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EACCES) {
		t.Skipf("this system does not let its users have process numbers of their own: %v", err)
	} else if err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	if cmd.ProcessState.ExitCode() == denied {
		t.Skip("this system does not let its users choose a process number")
	}
	if err != nil {
		t.Errorf("%v: %s", err, said.String())
	}
}

const denied = 77 // the exit code of again where it may not choose the next ID

func again() error {
	for range 1000 {
		first := exec.Command("true")
		g, err := group.Start(first, group.Killed)
		if err != nil {
			return err
		}
		if err := g.Wait(); err != nil {
			return err
		}
		pid := first.Process.Pid
		if err := os.WriteFile("/proc/sys/kernel/ns_last_pid", []byte(strconv.Itoa(pid-1)), 0); errors.Is(err, fs.ErrPermission) {
			os.Exit(denied)
		} else if err != nil {
			return err
		}
		other := exec.Command("sleep", "1000")
		other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := other.Start(); err != nil {
			return err
		}
		g.Kill()
		if err := other.Process.Signal(syscall.SIGTERM); err != nil {
			return err
		}
		_ = other.Wait()
		if other.Process.Pid != pid { // a thread of this process was quicker
			continue
		}
		if by := other.ProcessState.Sys().(syscall.WaitStatus).Signal(); by != syscall.SIGTERM {
			return fmt.Errorf("another group with the number was ended by %v", by)
		}
		return nil
	}
	return errors.New("no other process got the number")
}
