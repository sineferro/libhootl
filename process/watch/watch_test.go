// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/sineferro/libhootl/api/ended"
	"github.com/sineferro/libhootl/cli/program"
)

const (
	roleVar  = "WATCH_TEST_ROLE"
	stampVar = "WATCH_TEST_STAMP"
	token    = "a-token-of-the-program-above"
	dsn      = "https://public@sentry.example.invalid/7"
)

// roles are the programs that the test binary plays. Each is what a main function gives to Run.
var roles = map[string]func() (int, error){
	"done":   func() (int, error) { return 0, nil },
	"failed": func() (int, error) { return 4, errors.New("the door is shut\xff") },
	"panic": func() (int, error) {
		go func() { panic("the lamp is gone") }()
		select {}
	},
	"fatal": func() (int, error) { // a fatal error of the runtime, whose words are not in the crash text
		var mu sync.Mutex
		mu.Unlock()
		return 0, nil
	},
	// wordy returns an error whose line would be longer than one write may be.
	"wordy": func() (int, error) { return 6, errors.New("shut" + strings.Repeat("\x01", 3000)) },
	// goroutines returns how many there are as its code.
	"goroutines": func() (int, error) { return runtime.NumGoroutine(), nil },
	"quit":       func() (int, error) { return self(syscall.SIGQUIT) },
	"abort":      func() (int, error) { return self(syscall.SIGABRT) },
	"kill":       func() (int, error) { return self(syscall.SIGKILL) },
	"exit":       func() (int, error) { os.Exit(3); return 0, nil },
	// wait says on stdout that it runs, and then does what a line on stdin says.
	"wait": func() (int, error) {
		fmt.Println("running", os.Getpid())
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		switch strings.TrimSpace(line) {
		case "long": // a crash text far above what a pipe holds
			for range 1000 {
				go func() { select {} }()
			}
			debug.SetTraceback("all")
			panic(strings.Repeat("long ", 40000))
		case "panic":
			panic("asked")
		}
		return 7, nil
	},
	// tree says which processes it has, and what of the switches a process that it starts gets.
	"tree": func() (int, error) {
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), roleVar+"=env")
		out, err := c.Output()
		if err != nil {
			return 1, err
		}
		fmt.Print(string(out))
		return 0, nil
	},
}

func self(s syscall.Signal) (int, error) {
	if err := syscall.Kill(os.Getpid(), s); err != nil {
		return 1, err
	}
	select {}
}

func TestMain(m *testing.M) {
	role := os.Getenv(roleVar)
	switch {
	case role == "env":
		for _, name := range os.Environ() {
			if strings.HasPrefix(name, "LAMP_") {
				fmt.Println(name)
			}
		}
		os.Exit(0)
	case len(os.Args) == 2 && os.Args[1] == watcherArg, role != "":
		ofFirst()
		os.Exit(Run("lamp", os.Getenv(stampVar), roles[role]))
	}
	time.Local = time.UTC // as the watcher does
	os.Exit(m.Run())
}

// What a shell or flock has handed to the program is not the watcher's to hold, which may live on for a while.
func TestWatcherHoldsNoFile(t *testing.T) {
	asked, answer := make(chan struct{}, 1), make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked <- struct{}{}
		<-answer
		w.WriteHeader(http.StatusNoContent)
	}))
	defer s.Close()
	defer close(answer)
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	c := as(t, "done", telling(s.URL)...)
	c.ExtraFiles = []*os.File{write} // without close-on-exec, as a shell leaves it
	err = c.Run()
	write.Close()
	if err != nil {
		t.Fatal(err)
	}
	<-asked // the watcher is at work
	ends := []unix.PollFd{{Fd: int32(read.Fd()), Events: unix.POLLIN}}
	for {
		if _, err := unix.Poll(ends, 0); err != unix.EINTR {
			break
		}
	}
	if ends[0].Revents&unix.POLLHUP == 0 {
		t.Error("the watcher holds the pipe that the program was given")
	}
}

// above is the program above. It answers each message with 204 and hands it on.
func above(t *testing.T) (url string, got chan ended.Ended) {
	got = make(chan ended.Ended, 8)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e ended.Ended
		b, err := io.ReadAll(r.Body)
		if err == nil {
			err = json.Unmarshal(b, &e)
		}
		if err != nil || r.Method != http.MethodPost || r.URL.Path != "/v0/ended" || r.URL.Query().Get("enclosure") != "gpu-1" ||
			r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("the request is %s %s: %v", r.Method, r.URL, err)
		}
		w.WriteHeader(http.StatusNoContent)
		got <- e
	}))
	t.Cleanup(s.Close)
	return s.URL + "/v0/ended?enclosure=gpu-1", got
}

// as is a run of the test binary as the program of a role, with the switches of env.
func as(t *testing.T, role string, env ...string) *exec.Cmd {
	c := exec.CommandContext(t.Context(), os.Args[0])
	c.Env = append(append(os.Environ(), roleVar+"="+role, stampVar+"=v1.2.3"), env...)
	return c
}

func telling(url string) []string { return []string{"LAMP_TELL=" + url, "LAMP_TELL_TOKEN=" + token} }

func codeOf(t *testing.T, err error) int {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.ExitCode()
	}
	t.Fatal(err)
	return 0
}

var id = regexp.MustCompile(`^[0-9a-f]{32}$`)

// heard waits for the message, and checks what every message has.
func heard(t *testing.T, got chan ended.Ended) ended.Ended {
	t.Helper()
	select {
	case e := <-got:
		if !id.MatchString(e.ID) || e.Program != "lamp" || e.Version != "v1.2.3" || e.Began.IsZero() ||
			e.At.Before(e.Began) || e.Ran.Duration < 0 {
			t.Errorf("the message is %+v", e)
		}
		return e
	case <-t.Context().Done():
		t.Fatal("nobody was told")
		return ended.Ended{}
	}
}

func TestEnds(t *testing.T) {
	for _, c := range []struct {
		role          string
		exit, code    int // of the process, and in the message, -1 for none
		reason        ended.Reason
		error, stack  string // the beginning of the first, and a part of the second
		withoutAStack bool
	}{
		{role: "done", reason: ended.Done, withoutAStack: true},
		{role: "failed", exit: 4, code: 4, reason: ended.Failed, error: "the door is shut?", withoutAStack: true},
		{role: "wordy", exit: 6, code: 6, reason: ended.Failed, error: "shut\x01", withoutAStack: true},
		{role: "panic", exit: 2, code: 2, reason: ended.Crashed, error: "panic: the lamp is gone", stack: "watch_test.go"},
		{role: "fatal", exit: 2, code: 2, reason: ended.Crashed, error: unsaid, stack: "sync.(*Mutex).Unlock"},
		{role: "quit", exit: 2, code: 2, reason: ended.Crashed, error: "SIGQUIT: quit", stack: "goroutine "},
		{role: "abort", exit: 2, code: 2, reason: ended.Crashed, error: "SIGABRT: abort", stack: "goroutine "},
		{role: "kill", exit: -1, code: -1, reason: ended.Killed, withoutAStack: true},
		{role: "exit", exit: 3, code: -1, reason: ended.Killed, withoutAStack: true},
	} {
		t.Run(c.role, func(t *testing.T) {
			t.Parallel()
			url, got := above(t)
			cmd := as(t, c.role, telling(url)...)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			if exit := codeOf(t, cmd.Run()); exit != c.exit {
				t.Errorf("the program ends with %d, want %d: %s", exit, c.exit, &stderr)
			}
			e := heard(t, got)
			code := -1
			if e.Code != nil {
				code = *e.Code
			}
			if e.Reason != c.reason || code != c.code || !strings.HasPrefix(e.Error, c.error) ||
				(c.error == "") != (e.Error == "") ||
				!strings.Contains(e.Stack, c.stack) || c.withoutAStack != (e.Stack == "") {
				t.Errorf("the message is %s, %d, %q, stack %.300q", e.Reason, code, e.Error, e.Stack)
			}
			if !strings.HasPrefix(stderr.String(), "lamp: how it ends is told to 127.0.0.1:") ||
				!strings.Contains(stderr.String(), ", as LAMP_TELL says\n") || strings.Contains(stderr.String(), token) {
				t.Errorf("stderr is %.300q", &stderr)
			}
		})
	}
}

// Go finds a deadlock only if no goroutine waits for the kernel or the network, so the watcher must add none.
func TestNoGoroutine(t *testing.T) {
	url, got := above(t)
	off := codeOf(t, as(t, "goroutines").Run())
	if on := codeOf(t, as(t, "goroutines", telling(url)...).Run()); on != off || off == 0 {
		t.Errorf("with a watcher there are %d goroutines, without %d", on, off)
	}
	heard(t, got)
}

// A build without a stamp tells the version that Go knows of it.
func TestNoStamp(t *testing.T) {
	url, got := above(t)
	if err := as(t, "done", append(telling(url), stampVar+"=")...).Run(); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-got:
		if e.Version != program.Version() {
			t.Errorf("the version is %q, want %q", e.Version, program.Version())
		}
	case <-t.Context().Done():
		t.Fatal("nobody was told")
	}
}
