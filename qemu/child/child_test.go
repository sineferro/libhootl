// SPDX-License-Identifier: BSD-3-Clause

package child_test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/process/group"
	"github.com/sineferro/libhootl/qemu/child"
	"github.com/sineferro/libhootl/qemu/qmp"
)

const (
	failsafe = 20 * time.Second
	// lastWords is the wait that Finish promises.
	lastWords = 2 * time.Second
	// role is the environment variable that makes the test binary act as another program.
	role = "CHILD_TEST_ROLE"
	// waits is a command that runs until it is killed, or until the stream of held ends. That ends with the test, however the
	// test ends: a command that only slept would be left behind by a run that is killed.
	waits = "cat <&5 >/dev/null"
)

func TestMain(m *testing.M) {
	group.Reaper()
	var err error
	switch as := os.Getenv(role); as {
	case "":
		os.Exit(m.Run())
	case "leaver":
		err = leaver()
	default:
		err = caller(as)
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}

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

// each runs a test for a program that the kernel ends with its caller, where it does, and for one that a reaper ends.
func each(t *testing.T, test func(t *testing.T, reaped bool)) {
	t.Run("without a reaper", func(t *testing.T) { test(t, false) })
	t.Run("with a reaper", func(t *testing.T) { test(t, true) })
}

// shell is a script that runs as the program.
func shell(script string, reaped bool) child.Command {
	return child.Command{Path: "/bin/sh", Args: []string{"-c", script}, Reaped: reaped}
}

func start(t *testing.T, c child.Command) *child.Process {
	t.Helper()
	var p *child.Process
	var err error
	within(t, "the start", func() { p, err = child.Start(c) })
	must(t, err)
	t.Cleanup(func() { finish(t, p, clock.Real(), nil) })
	must(t, p.Monitor.SetReadDeadline(time.Now().Add(failsafe)))
	return p
}

func finish(t *testing.T, p *child.Process, clk clock.Clock, client *qmp.Client) {
	t.Helper()
	within(t, "the return of Finish", func() { p.Finish(clk, client) })
}

func ended(p *child.Process) bool {
	select {
	case <-p.Done():
		return true
	default:
		return false
	}
}

func line(t *testing.T, r io.Reader, want string) {
	t.Helper()
	if got, err := bufio.NewReader(r).ReadString('\n'); got != want+"\n" {
		t.Errorf("the program says %q, %v, want %q", got, err, want)
	}
}

// held is a stream whose other end the program inherits as descriptor 5, and so does what it starts. Reading it ends when they
// are all gone.
func held(t *testing.T, c *child.Command) net.Conn {
	t.Helper()
	ours, theirs, err := child.Pair()
	must(t, err)
	t.Cleanup(func() { ours.Close() })
	must(t, ours.SetReadDeadline(time.Now().Add(failsafe)))
	c.Files = append([]*os.File{theirs}, c.Files...)
	return ours
}

// waiting is a program that only waits.
func waiting(t *testing.T, reaped bool) child.Command {
	t.Helper()
	c := shell("exec "+waits, reaped)
	held(t, &c)
	return c
}

func allGone(t *testing.T, held net.Conn) {
	t.Helper()
	if rest, err := io.ReadAll(held); len(rest) > 0 || err != nil {
		t.Errorf("the program or one that it started is left: %q, %v", rest, err)
	}
}

func TestCommand(t *testing.T) {
	each(t, func(t *testing.T, reaped bool) {
		dir := t.TempDir()
		more, theirs, err := child.Pair()
		must(t, err)
		defer more.Close()
		var out, errs, console bytes.Buffer
		c := shell(`read asked <&3; echo "$asked $$" >&3; echo more >&5; echo "$KEPT $PWD" >&4; echo out; echo err >&2`, reaped)
		c.Env, c.Dir, c.Stdout, c.Stderr, c.Files = []string{"KEPT=1"}, dir, &out, &errs, []*os.File{theirs}
		c.Drain = func(p *child.Process) { _, _ = io.Copy(&console, p.Console) }
		p := start(t, c)
		_, err = fmt.Fprintln(p.Monitor, "asked")
		must(t, err)
		line(t, p.Monitor, fmt.Sprintf("asked %d", p.Pid))
		within(t, "the program's end", func() { <-p.Done() })
		if out.String() != "out\n" || errs.String() != "err\n" {
			t.Errorf("the program wrote %q and %q", out.String(), errs.String())
		}
		finish(t, p, clock.Real(), nil)
		if want := "1 " + dir + "\n"; console.String() != want {
			t.Errorf("its console has %q, want %q", console.String(), want)
		}
		must(t, more.SetReadDeadline(time.Now().Add(failsafe)))
		if b, err := io.ReadAll(more); err != nil || string(b) != "more\n" {
			t.Errorf("descriptor 5 gave %q, %v", b, err)
		}
	})
}

// A program that ends by itself ends its streams, though others run that were started later, and its last words are read.
func TestItsOwnEnd(t *testing.T) {
	each(t, func(t *testing.T, reaped bool) {
		var console bytes.Buffer
		over := make(chan struct{})
		c := shell(waits+" & read go <&3; echo last words >&4; exit 3", reaped)
		c.Drain = func(p *child.Process) {
			defer close(over)
			_, err := io.Copy(&console, p.Console)
			if err != nil {
				t.Errorf("the console ends with %v", err)
			}
		}
		left := held(t, &c)
		p := start(t, c)
		start(t, waiting(t, reaped))
		if ended(p) {
			t.Error("it is done though it runs")
		}
		_, err := fmt.Fprintln(p.Monitor, "go")
		must(t, err)
		if rest, err := io.ReadAll(p.Monitor); len(rest) > 0 || err != nil {
			t.Errorf("the monitor gives %q, %v", rest, err)
		}
		within(t, "Done", func() { <-p.Done() })
		if code := p.State().ExitCode(); code != 3 {
			t.Errorf("it ended with %d", code)
		}
		within(t, "the end of the console", func() { <-over })
		if console.String() != "last words\n" {
			t.Errorf("the console has %q", console.String())
		}
		allGone(t, left)
	})
}

func TestFinish(t *testing.T) {
	each(t, func(t *testing.T, reaped bool) {
		c := shell(waits+" & echo ready >&3; wait", reaped)
		left := held(t, &c)
		p := start(t, c)
		line(t, p.Monitor, "ready")
		var all sync.WaitGroup
		for range 4 {
			all.Go(func() {
				p.Finish(nil, nil) // a nil clock is the real one
				if !ended(p) {
					t.Error("it returns while the program runs")
				}
			})
		}
		within(t, "the return of each Finish", all.Wait)
		allGone(t, left)
		for name, conn := range map[string]net.Conn{"monitor": p.Monitor, "console": p.Console} {
			if _, err := conn.Write([]byte{0}); !errors.Is(err, net.ErrClosed) {
				t.Errorf("the %s is open still: %v", name, err)
			}
		}
	})
}

func TestFinishWaitsForTheConsole(t *testing.T) {
	for name, slow := range map[string]bool{"until it is read": false, "for 2 seconds": true} {
		t.Run(name, func(t *testing.T) {
			let, reads := make(chan struct{}), make(chan struct{})
			c := waiting(t, false)
			c.Drain = func(*child.Process) { close(reads); <-let }
			p := start(t, c)
			within(t, "the call of Drain", func() { <-reads })
			clk := clock.NewDriven(time.Unix(0, 0))
			returned := make(chan struct{})
			go func() { defer close(returned); p.Finish(clk, nil) }()
			must(t, clk.BlockUntil(1, failsafe))
			clk.Advance(lastWords - 1)
			select {
			case <-returned:
				t.Error("Finish did not wait")
			case <-time.After(20 * time.Millisecond):
			}
			if slow {
				clk.Advance(1)
			} else {
				close(let)
			}
			within(t, "the return of Finish", func() { <-returned })
			if slow {
				close(let)
			}
		})
	}
}

// greeted answers as QEMU's monitor does until the client has made itself known, and then tells an event.
const greeted = `echo '{"QMP": {"version": {"qemu": {"major": 11, "minor": 1, "micro": 0}}}}' >&3
read asked <&3; echo '{"return": {}, "id": 1}' >&3; echo '{"event": "RESET"}' >&3; `

func TestFinishWaitsForTheClient(t *testing.T) {
	c := shell(greeted+"exec "+waits, false)
	held(t, &c)
	p := start(t, c)
	told, let := make(chan struct{}), make(chan struct{})
	client, err := qmp.New(t.Context(), p.Monitor, qmp.Options{Handler: func(qmp.Event) { close(told); <-let }})
	must(t, err)
	within(t, "the event", func() { <-told })
	returned := make(chan struct{})
	go func() { defer close(returned); p.Finish(clock.Real(), client) }()
	within(t, "the program's end", func() { <-p.Done() })
	select {
	case <-returned:
		t.Error("Finish returned with an event in work")
	case <-time.After(20 * time.Millisecond):
	}
	close(let)
	within(t, "the return of Finish", func() { <-returned })
}

// leaver answers as the program does, and leaves a process outside its group that has the monitor open.
func leaver() error {
	cmd := exec.Command("cat")
	cmd.Stdin = os.NewFile(5, "held")
	cmd.ExtraFiles = []*os.File{os.NewFile(3, "monitor")}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return syscall.Exec("/bin/sh", []string{"sh", "-c", fmt.Sprintf("echo %d >&4; ", cmd.Process.Pid) + greeted +
		"exec " + waits}, os.Environ())
}

func TestFinishThoughAnotherHasTheMonitor(t *testing.T) {
	stray := 0
	t.Cleanup(func() {
		if stray != 0 {
			_ = syscall.Kill(stray, syscall.SIGKILL)
		}
	})
	c := child.Command{Path: os.Args[0], Env: append(os.Environ(), role+"=leaver"),
		Drain: func(p *child.Process) {
			_, _ = fmt.Fscan(p.Console, &stray)
			_, _ = io.Copy(io.Discard, p.Console)
		}}
	held(t, &c)
	p := start(t, c)
	told := make(chan struct{})
	client, err := qmp.New(t.Context(), p.Monitor, qmp.Options{Handler: func(qmp.Event) { close(told) }})
	must(t, err)
	within(t, "the event", func() { <-told })
	finish(t, p, clock.Real(), client)
	if stray == 0 {
		t.Fatal("the program did not tell of the process that it left")
	}
	must(t, syscall.Kill(stray, syscall.SIGKILL)) // it was there until now, or this fails
}

func TestNoProgram(t *testing.T) {
	each(t, func(t *testing.T, reaped bool) {
		defer debug.SetGCPercent(debug.SetGCPercent(-1)) // the collector would close what nobody holds any more
		before := 0
		for i := range 5 {
			c := child.Command{Path: "/none", Reaped: reaped, Drain: func(*child.Process) { t.Error("there is a console") }}
			left := held(t, &c)
			if p, err := child.Start(c); !errors.Is(err, fs.ErrNotExist) || p != nil {
				t.Errorf("it gives %v, %v", p, err)
			}
			allGone(t, left)
			left.Close()
			open, err := os.ReadDir("/dev/fd")
			must(t, err)
			if i == 0 { // the first start may open what the runtime keeps
				before = len(open)
			} else if len(open) != before {
				t.Fatalf("%d descriptors are open, and %d after the start before", len(open), before)
			}
		}
	})
}

func TestAConsoleThatNobodyReads(t *testing.T) {
	p := start(t, shell("i=0; while [ $i -lt 50000 ]; do echo a line of the console; i=$((i+1)); done >&4", false))
	within(t, "the program's end", func() { <-p.Done() })
}

func TestTakeBack(t *testing.T) {
	got := make(chan string, 1)
	p := start(t, waiting(t, false))
	_, err := io.WriteString(p.Console, "typed\n")
	must(t, err)
	go func() {
		s, _ := bufio.NewReader(p.Theirs).ReadString('\n')
		got <- s
	}()
	within(t, "the text", func() {
		if s := <-got; s != "typed\n" {
			t.Errorf("taken back %q", s)
		}
	})
}

// caller runs a program, and waits to be killed, or for the end of the test, which is that of its standard input. Descriptor 3 is
// a stream of the test's, and the program tells there that it runs.
func caller(as string) error {
	told := os.NewFile(3, "told")
	life := told
	if as == "cut off" { // as in a test whose run is killed, the program waits for a stream of its caller's
		ours, theirs, err := child.Pair()
		if err != nil {
			return err
		}
		defer ours.Close()
		life = theirs
	}
	script := waits + " & echo ready >&6; wait"
	if as == "alone" {
		script = "echo ready >&6; exec " + waits
	}
	c := shell(script, as == "reaped")
	c.Files = []*os.File{life, told}
	if _, err := child.Start(c); err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	return errors.New("the test has ended")
}

// The package ends the program that is alone, and with a reaper also what that has started. Without one, what it has started has
// to end by itself. In these tests it does, so that a run of them that is killed leaves nothing behind.
func TestItsCallerIsKilled(t *testing.T) {
	for _, as := range []string{"alone", "reaped", "cut off"} {
		t.Run(as, func(t *testing.T) {
			ours, theirs, err := child.Pair()
			must(t, err)
			defer ours.Close()
			must(t, ours.SetReadDeadline(time.Now().Add(failsafe)))
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), role+"="+as)
			cmd.ExtraFiles = []*os.File{theirs}
			_, err = cmd.StdinPipe()
			must(t, err)
			must(t, cmd.Start())
			theirs.Close()
			out := bufio.NewReader(ours)
			if said, err := out.ReadString('\n'); said != "ready\n" {
				t.Errorf("the program says %q, %v", said, err)
			}
			must(t, cmd.Process.Kill())
			_ = cmd.Wait()
			if rest, err := io.ReadAll(out); len(rest) > 0 || err != nil {
				t.Errorf("the program or one that it started is left: %q, %v", rest, err)
			}
		})
	}
}

// A program that is started while the streams of another are made inherits none of them: it would keep them open.
func TestStreamsOfOthers(t *testing.T) {
	stop := make(chan struct{})
	var makers sync.WaitGroup
	for range 4 {
		makers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				ours, theirs, err := child.Pair()
				if err != nil {
					t.Error(err)
					return
				}
				ours.Close()
				theirs.Close()
			}
		})
	}
	defer func() { close(stop); makers.Wait() }()
	var programs sync.WaitGroup
	for range 4 { // many, as few of them start at the moment at which a stream could go astray
		programs.Go(func() {
			for range 100 {
				sockets, err := exec.Command("/bin/sh", "-c", "for f in /dev/fd/*; do [ ! -S $f ] || echo $f; done").Output()
				if len(sockets) > 0 || err != nil {
					t.Errorf("a program has inherited %q, %v", sockets, err)
					return
				}
			}
		})
	}
	programs.Wait()
}

func TestQuote(t *testing.T) {
	if got := child.Quote("a,b,,c=d"); got != "a,,b,,,,c=d" {
		t.Errorf("quoted %q", got)
	}
}

func TestCapped(t *testing.T) {
	var mu sync.Mutex
	var kept bytes.Buffer
	w := child.Capped(&mu, &kept, 5)
	for _, s := range []string{"abc", "def", "ghi"} {
		if n, err := w.Write([]byte(s)); n != 3 || err != nil {
			t.Errorf("a write gives %d, %v", n, err)
		}
	}
	if kept.String() != "abcde" {
		t.Errorf("kept %q", kept.String())
	}
}

// One Capped may be the standard output and the standard error of a program, which are read by two goroutines.
func TestCappedByTwo(t *testing.T) {
	var mu sync.Mutex
	var kept strings.Builder
	w := child.Capped(&mu, &kept, 1500)
	var all sync.WaitGroup
	for range 2 {
		all.Go(func() {
			for range 1000 {
				_, _ = w.Write([]byte("x"))
			}
		})
	}
	all.Wait()
	if kept.Len() != 1500 {
		t.Errorf("kept %d bytes", kept.Len())
	}
}
