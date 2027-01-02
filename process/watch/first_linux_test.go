// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/sineferro/libhootl/api/ended"
	"github.com/sineferro/libhootl/clock"
)

const (
	clockVar = "WATCH_TEST_CLOCK" // "still" or "driven": the clock of a process 1
	goneVar  = "WATCH_TEST_GONE"  // the binary removes itself, so that it cannot be started again
)

var handedOn = []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2}

func init() {
	// self says what the program is.
	roles["self"] = func() (int, error) {
		fmt.Printf("%d %q\n", os.Getpid(), os.Args[1:])
		return 0, nil
	}
	// signals says which signals reach it, and ends when all have.
	roles["signals"] = func() (int, error) {
		got := make(chan os.Signal, len(handedOn))
		signal.Notify(got, handedOn...)
		fmt.Println("running")
		for range handedOn {
			fmt.Println(<-got)
		}
		return 5, nil
	}
	// orphan leaves a process to process 1, ends it, and returns once that has reaped it.
	roles["orphan"] = func() (int, error) {
		out, err := exec.Command("sh", "-c", "sleep 1000 >/dev/null 2>&1 & echo $!").Output()
		if err != nil {
			return 1, err
		}
		of, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			return 1, err
		}
		if err := syscall.Kill(of, syscall.SIGKILL); err != nil {
			return 1, err
		}
		for syscall.Kill(of, 0) == nil { // a zombie still takes a signal
			runtime.Gosched()
		}
		return 0, nil
	}
	// leaves ends while a process that it has started runs on, which holds its output.
	roles["leaves"] = func() (int, error) {
		c := exec.Command("sleep", "1000")
		c.Stdout = os.Stdout
		return 0, c.Start()
	}
}

func init() {
	// terminal says what it reads from its terminal, and then which signals reach it, until SIGUSR1.
	roles["terminal"] = func() (int, error) {
		got := make(chan os.Signal, 4)
		signal.Notify(got, syscall.SIGINT, syscall.SIGUSR1)
		fmt.Println("running")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			return 1, err
		}
		fmt.Print(line)
		for s := range got {
			fmt.Println(s)
			if s == syscall.SIGUSR1 {
				break
			}
		}
		return 0, nil
	}
	// hup says whether SIGHUP is ignored.
	roles["hup"] = func() (int, error) {
		fmt.Println(signal.Ignored(syscall.SIGHUP))
		return 0, nil
	}
}

// ofFirst prepares a role that is process 1.
func ofFirst() {
	if path := os.Args[0]; os.Getenv(goneVar) != "" {
		if err := os.Remove(path); err != nil {
			panic(err)
		}
	}
	how := os.Getenv(clockVar)
	if how == "" || os.Getpid() != 1 {
		return
	}
	d := clock.NewDriven(epoch)
	clocked = func() clock.Clock { return d }
	if how != "driven" {
		return
	}
	go func() {
		if err := d.BlockUntil(1, time.Minute); err != nil {
			panic(err)
		}
		d.Advance(patience - 1)
		fmt.Fprintf(os.Stderr, "%d timer is left short of 5 s\n", d.Waiters())
		d.Advance(1)
	}()
}

// asFirst makes c process 1 of a PID namespace of its own, starts it, and skips the test where the system allows none.
func asFirst(t *testing.T, c *exec.Cmd) {
	t.Helper()
	// With the test binary ends process 1, and with that all in its namespace.
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.Cloneflags, c.SysProcAttr.Pdeathsig = syscall.CLONE_NEWUSER|syscall.CLONE_NEWPID, syscall.SIGKILL
	c.SysProcAttr.UidMappings = []syscall.SysProcIDMap{{HostID: os.Getuid(), Size: 1}}
	err := c.Start()
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EACCES) {
		t.Skipf("this system does not let its users have process numbers of their own: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// once waits for the message, which is there by the time process 1 has ended, and for no second one.
func once(t *testing.T, got chan ended.Ended) ended.Ended {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("%d messages when process 1 has ended, want 1", len(got))
	}
	return heard(t, got)
}

// Process 1 ends as the program did, and the program tells it: a second process alone would end with process 1.
func TestFirstEnds(t *testing.T) {
	for _, c := range []struct {
		role, env string
		exit      int
		reason    ended.Reason
		error     string
	}{
		{role: "done", reason: ended.Done},
		{role: "failed", exit: 4, reason: ended.Failed, error: "the door is shut?"},
		{role: "kill", exit: 128 + 9, reason: ended.Killed},
		{role: "exit", exit: 3, reason: ended.Killed},
		{role: "quit", exit: 2, reason: ended.Crashed, error: "SIGQUIT: quit"},
		{role: "panic", env: "GOTRACEBACK=crash", exit: 128 + 6, reason: ended.Crashed, error: "panic: the lamp is gone"},
	} {
		t.Run(c.role, func(t *testing.T) {
			t.Parallel()
			url, got := above(t)
			cmd := as(t, c.role, append(telling(url), c.env)...)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			asFirst(t, cmd)
			if exit := codeOf(t, cmd.Wait()); exit != c.exit {
				t.Errorf("process 1 ends with %d, want %d: %.300s", exit, c.exit, &stderr)
			}
			if e := once(t, got); e.Reason != c.reason || e.Error != c.error {
				t.Errorf("the message is %s, %q", e.Reason, e.Error)
			}
			if n := strings.Count(stderr.String(), "lamp: how it ends is told to "); n != 1 {
				t.Errorf("stderr says %d times that it is told: %.300q", n, &stderr)
			}
		})
	}
}

// One crash that is told proves little: without process 1 staying, some of many were lost.
func TestFirstCrashes(t *testing.T) {
	for n := range 20 {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			url, got := above(t)
			cmd := as(t, "panic", telling(url)...)
			asFirst(t, cmd)
			if exit := codeOf(t, cmd.Wait()); exit != 2 {
				t.Errorf("process 1 ends with %d", exit)
			}
			e := once(t, got)
			if e.Reason != ended.Crashed || e.Error != "panic: the lamp is gone" || e.Code == nil || *e.Code != 2 {
				t.Errorf("the message is %+v", e)
			}
		})
	}
}

// Off, the program is process 1 itself. On, it is not, and has the arguments and the environment without the switches.
func TestFirstOrNot(t *testing.T) {
	url, got := above(t)
	for want, env := range map[string][]string{`1 ["a" "two words"]`: nil, ` ["a" "two words"]`: telling(url)} {
		cmd := as(t, "self", env...)
		cmd.Args = append(cmd.Args, "a", "two words")
		var out strings.Builder
		cmd.Stdout = &out
		asFirst(t, cmd)
		err := cmd.Wait()
		said := out.String()
		if err != nil || !strings.HasSuffix(said, want+"\n") || env != nil && strings.HasPrefix(said, "1 ") {
			t.Errorf("the program says %q, %v, want %q", &out, err, want)
		}
	}
	once(t, got)
	cmd := as(t, "tree", append(telling(url), "LAMP_SENTRY_DSN="+dsn, "LAMP_TIMINGS=/x")...)
	var out strings.Builder
	cmd.Stdout = &out
	asFirst(t, cmd)
	if err := cmd.Wait(); err != nil || out.String() != "LAMP_TIMINGS=/x\n" {
		t.Errorf("a process that the program starts has %q, %v", &out, err)
	}
	once(t, got)
}

// startFirst starts the program of a role as process 1, and returns once it has said a line.
func startFirst(t *testing.T, role string, env ...string) (c *exec.Cmd, in io.Writer, out *bufio.Reader) {
	t.Helper()
	c = as(t, role, env...)
	w, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.Stderr = &strings.Builder{}
	asFirst(t, c)
	out = bufio.NewReader(r)
	if line, err := out.ReadString('\n'); !strings.HasPrefix(line, "running") {
		t.Fatalf("the program says %q, %v: %s", line, err, c.Stderr)
	}
	return c, w, out
}

func TestFirstHandsOn(t *testing.T) {
	url, got := above(t)
	c, _, out := startFirst(t, "signals", telling(url)...)
	for _, s := range handedOn {
		if err := c.Process.Signal(s); err != nil {
			t.Fatal(err)
		}
		if line, err := out.ReadString('\n'); line != s.String()+"\n" {
			t.Fatalf("%v was sent, and the program says %q, %v", s, line, err)
		}
	}
	if exit := codeOf(t, c.Wait()); exit != 5 {
		t.Errorf("process 1 ends with %d", exit)
	}
	once(t, got)
}

// pty is a new terminal: what is written to the first is typed at the second.
func pty(t *testing.T) (typing, terminal *os.File) {
	t.Helper()
	typing, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no terminal can be had: %v", err)
	}
	t.Cleanup(func() { typing.Close() })
	fd := int(typing.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	terminal, err = os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { terminal.Close() })
	return typing, terminal
}

// As under docker run -it: process 1 leads the session of the terminal. A key that signals reaches the program once, and
// Ctrl-Z, with no shell that would let the program go on, does not stop it for good.
func TestFirstOnATerminal(t *testing.T) {
	url, got := above(t)
	typing, terminal := pty(t)
	c := as(t, "terminal", telling(url)...)
	c.Stdin, c.SysProcAttr = terminal, &syscall.SysProcAttr{Setsid: true, Setctty: true}
	r, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	asFirst(t, c)
	out := bufio.NewReader(r)
	type_ := func(keys, want string) {
		t.Helper()
		if _, err := typing.WriteString(keys); err != nil {
			t.Fatal(err)
		}
		if line, err := out.ReadString('\n'); line != want+"\n" {
			t.Fatalf("after %q the program says %q, %v, want %q", keys, line, err, want)
		}
	}
	type_("", "running")
	type_("\x1agoes on\n", "goes on")
	type_("\x03", "interrupt")
	// Process 1 hands on in the order of the signals, so what it had of Ctrl-C would come first.
	if err := c.Process.Signal(syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	type_("", syscall.SIGUSR1.String())
	if err := c.Wait(); err != nil {
		t.Error(err)
	}
	once(t, got)
}

// A SIGHUP that process 1 was started to ignore, as by nohup, stays ignored for the program.
func TestFirstKeepsIgnored(t *testing.T) {
	url, got := above(t)
	c := as(t, "hup", telling(url)...)
	c.Path, c.Args = "/bin/sh", []string{"sh", "-c", `trap "" HUP; exec "$0"`, os.Args[0]}
	var out strings.Builder
	c.Stdout = &out
	asFirst(t, c)
	if err := c.Wait(); err != nil || out.String() != "true\n" {
		t.Errorf("the program says %q, %v", &out, err)
	}
	once(t, got)
}

func TestFirstReaps(t *testing.T) {
	url, got := above(t)
	cmd := as(t, "orphan", telling(url)...)
	asFirst(t, cmd)
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
	once(t, got)
}

// Process 1 waits for the watcher alone. The clock stands still, so a wait for another would not end.
func TestFirstLeaves(t *testing.T) {
	url, got := above(t)
	cmd := as(t, "leaves", append(telling(url), clockVar+"=still")...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	asFirst(t, cmd)
	if _, err := io.ReadAll(out); err != nil { // it ends with the process that was left, which the namespace ends
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
	once(t, got)
}

// childBy returns the child of pid whose arguments are, or are not, those of a watcher.
func childBy(t *testing.T, pid int, isWatcher bool) int {
	t.Helper()
	for _, child := range childrenOf(t, pid) {
		line, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", child))
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(strings.Split(string(line), "\x00"), watcherArg) == isWatcher {
			return child
		}
	}
	t.Fatalf("process 1 has no child with watcher %t", isWatcher)
	return 0
}

// A watcher that hangs delays the end by 5 s, and one that is gone by nothing.
func TestFirstAndItsWatcher(t *testing.T) {
	for _, c := range []struct {
		clock, said string
		signal      syscall.Signal
	}{
		{"driven", "1 timer is left short of 5 s\n", syscall.SIGSTOP},
		{"still", "", syscall.SIGKILL},
	} {
		url, got := above(t)
		cmd, in, _ := startFirst(t, "wait", append(telling(url), clockVar+"="+c.clock)...)
		if n := len(childrenOf(t, cmd.Process.Pid)); n != 2 {
			t.Fatalf("process 1 has %d children, want the watcher and the program", n)
		}
		if err := syscall.Kill(childBy(t, cmd.Process.Pid, true), c.signal); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(in)
		stderr := cmd.Stderr.(*strings.Builder)
		if exit := codeOf(t, cmd.Wait()); exit != 7 || !strings.HasSuffix(stderr.String(), c.said) {
			t.Errorf("%v: process 1 ends with %d and says %q", c.signal, exit, stderr)
		}
		if len(got) != 0 {
			t.Errorf("%v: told without a watcher", c.signal)
		}
	}
}

// Where the program cannot be started again, it stays process 1 itself, and says that nobody is told.
func TestFirstAlone(t *testing.T) {
	url, _ := above(t)
	binary, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "lamp")
	if err := os.WriteFile(path, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := as(t, "self", append(telling(url), goneVar+"=yes")...)
	cmd.Path, cmd.Args = path, []string{path}
	var out, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &stderr
	asFirst(t, cmd)
	err = cmd.Wait()
	if err != nil || out.String() != "1 []\n" || !strings.HasPrefix(stderr.String(), "lamp: nobody is told how it ends: ") {
		t.Errorf("%v, out %q, stderr %q", err, &out, &stderr)
	}
}
