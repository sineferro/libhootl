// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/sineferro/libhootl/api/ended"
)

// childrenOf returns the processes whose parent is pid.
func childrenOf(t *testing.T, pid int) (all []int) {
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		n, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + d.Name() + "/stat")
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		// The second field is the program's name in brackets, which may hold blanks.
		if f := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:])); f[1] == strconv.Itoa(pid) {
			all = append(all, n)
		}
	}
	return all
}

// running starts the program of the role wait, and returns once it runs, with the process ID of its watcher.
func running(t *testing.T, env ...string) (c *exec.Cmd, say func(string), watcherPID int) {
	c = as(t, "wait", env...)
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	of, err := strconv.Atoi(strings.Fields(line)[1])
	if err != nil {
		t.Fatal(err)
	}
	children := childrenOf(t, of)
	if len(children) != 1 {
		t.Fatalf("the program has the children %v, want its watcher alone", children)
	}
	return c, func(what string) { fmt.Fprintln(in, what) }, children[0]
}

// untilIgnored waits until the process pid ignores s, as the kernel tells it.
func untilIgnored(t *testing.T, pid int, s syscall.Signal) {
	t.Helper()
	for {
		status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
		if err != nil {
			t.Fatal(err)
		}
		_, after, _ := strings.Cut(string(status), "\nSigIgn:\t")
		mask, _, _ := strings.Cut(after, "\n")
		ignored, err := strconv.ParseUint(mask, 16, 64)
		if err != nil {
			t.Fatal(err) // as of a process that has ended, which has none
		}
		if ignored>>(s-1)&1 == 1 {
			return
		}
		runtime.Gosched()
	}
}

// The token reaches the watcher by the pipe alone, and the watcher holds nothing that somebody may read to its end.
func TestWatcherProcess(t *testing.T) {
	url, got := above(t)
	for _, name := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "HTTPS_PROXY", "NO_PROXY"} {
		t.Setenv(name, "") // restores what was there
		os.Unsetenv(name)
	}
	env := append(telling(url), "LAMP_SENTRY_DSN="+dsn, "NO_PROXY=localhost", "TOKEN_OF_THE_PROGRAM="+token)
	c, say, watcher := running(t, env...)
	dir := fmt.Sprintf("/proc/%d/", watcher)
	wants := map[string]string{"cmdline": os.Args[0] + "\x00" + watcherArg + "\x00", "environ": "NO_PROXY=localhost\x00"}
	for file, want := range wants {
		if b, err := os.ReadFile(dir + file); err != nil || string(b) != want {
			t.Errorf("%s of the watcher is %q, %v; want %q", file, b, err, want)
		}
	}
	for link, want := range map[string]string{"cwd": "/", "fd/1": os.DevNull, "fd/2": os.DevNull} {
		if is, err := os.Readlink(dir + link); err != nil || is != want {
			t.Errorf("%s of the watcher is %q, %v; want %s", link, is, err, want)
		}
	}
	if session, err := unix.Getsid(watcher); err != nil || session != watcher {
		t.Errorf("the watcher is in the session %d, %v", session, err)
	}
	// A service manager sends these to all processes of a unit.
	untilIgnored(t, watcher, syscall.SIGHUP) // the last that it learns to ignore
	for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		if err := syscall.Kill(watcher, s); err != nil {
			t.Fatal(err)
		}
	}
	say("")
	if code := codeOf(t, c.Wait()); code != 7 {
		t.Errorf("the program ends with %d", code)
	}
	if e := heard(t, got); e.Reason != ended.Failed {
		t.Errorf("the message is %+v", e)
	}
}

// A watcher that takes nothing must not hold up the end of a program, however long the crash text is.
func TestStoppedWatcher(t *testing.T) {
	url, got := above(t)
	c, say, watcher := running(t, telling(url)...)
	if err := syscall.Kill(watcher, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(watcher, syscall.SIGCONT) })
	say("long")
	if code := codeOf(t, c.Wait()); code != 2 {
		t.Errorf("the program ends with %d", code)
	}
	if err := syscall.Kill(watcher, syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	e := heard(t, got)
	if e.Reason != ended.Crashed || !strings.HasPrefix(e.Error, "panic: long long") || len(e.Error) != ended.MaxError ||
		len(e.Stack) != ended.MaxStack {
		t.Errorf("the message is %s, %d bytes of error, %d of stack", e.Reason, len(e.Error), len(e.Stack))
	}
}

func TestKilledWatcher(t *testing.T) {
	for what, want := range map[string]int{"": 7, "panic": 2} {
		url, got := above(t)
		c, say, watcher := running(t, telling(url)...)
		gone, err := unix.PidfdOpen(watcher, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(gone)
		if err := syscall.Kill(watcher, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		// Only once it has ended has the pipe no reader.
		for {
			if _, err := unix.Poll([]unix.PollFd{{Fd: int32(gone), Events: unix.POLLIN}}, -1); err != unix.EINTR {
				break
			}
		}
		say(what)
		if code := codeOf(t, c.Wait()); code != want {
			t.Errorf("%q: the program ends with %d, want %d", what, code, want)
		}
		if len(got) != 0 {
			t.Errorf("%q: told without a watcher", what)
		}
	}
}

// Off, which is the default, there is no second process, and no switch is left for what the program starts.
func TestOffAndEnvironment(t *testing.T) {
	c := as(t, "wait", "LAMP_TELL=", "LAMP_SENTRY_DSN=", "LAMP_SENTRY_ENVIRONMENT=lab")
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	c.Stderr = &stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := out.Read(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
	if children := childrenOf(t, c.Process.Pid); len(children) != 0 {
		t.Errorf("off, the program has the children %v", children)
	}
	fmt.Fprintln(in)
	if code := codeOf(t, c.Wait()); code != 7 || stderr.Len() != 0 {
		t.Errorf("off, the program ends with %d and says %q", code, &stderr)
	}
	url, got := above(t)
	env := append(telling(url), "LAMP_SENTRY_DSN="+dsn, "LAMP_SENTRY_ENVIRONMENT=lab", "LAMP_TIMINGS=/x")
	left, err := as(t, "tree", env...).Output()
	if err != nil || string(left) != "LAMP_TIMINGS=/x\n" {
		t.Errorf("a process that the program starts has %q, %v", left, err)
	}
	heard(t, got)
}
