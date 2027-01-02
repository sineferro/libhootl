// SPDX-License-Identifier: BSD-3-Clause

package program

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
)

func testProgram(err error) *cobra.Command {
	paint := &cobra.Command{Use: "paint WALL", Short: "Paint a wall", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, _ []string) error { fmt.Fprintln(c.OutOrStdout(), "painted"); return err }}
	paint.Flags().String("colour", "", "which")
	if err := paint.MarkFlagRequired("colour"); err != nil {
		panic(err)
	}
	doors := &cobra.Command{Use: "doors", Short: "See to doors"}
	doors.AddCommand(&cobra.Command{Use: "shut", Short: "Shut them", RunE: func(*cobra.Command, []string) error { return nil }},
		&cobra.Command{Use: "knock", Short: "Knock", Run: func(c *cobra.Command, _ []string) { c.Println("knocked") }},
		&cobra.Command{Use: "paint", Short: "Nothing yet"})
	return New("house", "Do a house", "Do a house, room by room.", doors,
		Exits(paint, Exit{10, "it is wet"}, Exit{exitcode.Done, "it is dry"}))
}

func TestNoneEmpty(t *testing.T) {
	for args, want := range map[string]exitcode.Code{"paint wall --colour=": exitcode.Usage,
		"paint wall --colour red": exitcode.Done, "doors shut": exitcode.Done} {
		root := testProgram(nil)
		root.PersistentPreRunE = NoneEmpty
		var stderr strings.Builder
		if got := Run(t.Context(), root, strings.Fields(args), io.Discard, &stderr); got != want ||
			(want == exitcode.Usage) != strings.Contains(stderr.String(), "--colour is given and empty") {
			t.Errorf("%s ends with %d and says %q, want %d", args, got, stderr.String(), want)
		}
	}
}

func TestRun(t *testing.T) {
	const paint = "paint wall --colour red"
	for _, c := range []struct {
		args           string
		err            error
		code           exitcode.Code
		stdout, stderr string // what the first begins with, and all of the second
	}{
		{paint, nil, 0, "painted\n", ""},
		{paint, exitcode.Code(10).Of(errors.New("wet")), 10, "painted\n", "house paint: wet\n"},
		{paint, fmt.Errorf("the wall: %w", exitcode.Refused.Of(errors.New("no"))), 4, "painted\n", "house paint: the wall: no\n"},
		{paint, exitcode.Usage.Of(exitcode.Findings.Of(errors.New("cracks"))), 1, "painted\n", "house paint: cracks\n"},
		{paint, errors.New("nobody saw to this"), 5, "painted\n", "house paint: internal error: nobody saw to this\n"},
		{paint, exitcode.Usagef("no %s", "red"), 2, "painted\n", "house paint: no red\n"},
		{"paint wall", nil, 2, "", "house paint: required flag(s) \"colour\" not set\nsee house paint --help\n"},
		{"paint --colour red", nil, 2, "", "house paint: accepts 1 arg(s), received 0\nsee house paint --help\n"},
		{paint + " --gloss", nil, 2, "", "house paint: unknown flag: --gloss\nsee house paint --help\n"},
		{"", nil, 0, "Do a house, room by room.\n", ""},
		{"--help", nil, 0, "Do a house, room by room.\n", ""},
		{"roof", nil, 2, "", "house: unknown command \"roof\" for \"house\"\nsee house --help\n"},
		{"--", nil, 2, "", "house: see house --help\n"},
		{"doors", nil, 0, "See to doors.\n", ""},
		{"doors shut", nil, 0, "", ""},
		{"doors knock", nil, 0, "knocked\n", ""},
		{"doors knock --loud", nil, 2, "", "house doors knock: unknown flag: --loud\nsee house doors knock --help\n"},
		{"doors paint", nil, 0, "Nothing yet.\n", ""},
		{"doors slam", nil, 2, "", "house doors: unknown command \"slam\" for \"house doors\"\nsee house doors --help\n"},
		{"help doors shut", nil, 0, "Shut them.\n", ""},
		{"help roof", nil, 2, "", "house help: there is no command \"roof\"\nsee house help --help\n"},
		{"help doors slam", nil, 2, "", "house help: there is no command \"doors slam\"\nsee house help --help\n"},
		{"version", nil, 0, Version() + "\n", ""},
		{"--version", nil, 0, Version() + "\n", ""},
		{"--version=false", nil, 2, "", "house: see house --help\n"},
		{"version 2", nil, 2, "", "house version: unknown command \"2\" for \"house version\"\nsee house version --help\n"},
		{"completion", nil, 0, "Generate the autocompletion script for bash, zsh or fish.\n", ""},
		{"completion csh", nil, 2, "",
			"house completion: unknown command \"csh\" for \"house completion\"\nsee house completion --help\n"},
		{"__complete help do", nil, 0, "doors\tSee to doors\n",
			"Completion ended with directive: ShellCompDirectiveNoFileComp\n"},
	} {
		var stdout, stderr bytes.Buffer
		code := Run(t.Context(), testProgram(c.err), strings.Fields(c.args), &stdout, &stderr)
		if code != c.code || !strings.HasPrefix(stdout.String(), c.stdout) || c.stdout == "" && stdout.Len() > 0 ||
			stderr.String() != c.stderr {
			t.Errorf("%q: %d, %q, %q", c.args, code, stdout.String(), stderr.String())
		}
	}
}

func TestInterrupted(t *testing.T) {
	ctrlC := errors.New("interrupt signal received")
	ended, end := context.WithCancelCause(t.Context())
	end(ctrlC)
	for name, c := range map[string]struct {
		ctx  context.Context
		err  error
		want exitcode.Code
		says string
	}{
		"the command's context":      {ended, fmt.Errorf("step 3: %w", context.Canceled), exitcode.Interrupted, "interrupted"},
		"why it ended":               {ended, ctrlC, exitcode.Interrupted, "interrupted"},
		"a context of its own":       {t.Context(), context.Canceled, exitcode.Internal, "internal error: context canceled"},
		"another error at that time": {ended, io.ErrUnexpectedEOF, exitcode.Internal, "internal error: unexpected EOF"},
		"an error with a code":       {ended, exitcode.Findings.Of(context.Canceled), exitcode.Findings, "context canceled"},
		"a clean end":                {ended, nil, exitcode.Done, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var stderr bytes.Buffer
			does := &cobra.Command{Use: "do", RunE: func(*cobra.Command, []string) error { return c.err }}
			code := Run(c.ctx, New("lamp", "Light a lamp", "", does), []string{"do"}, io.Discard, &stderr)
			want := ""
			if c.says != "" {
				want = "lamp do: " + c.says + "\n"
			}
			if code != c.want || stderr.String() != want {
				t.Errorf("exit code %d, %q; want %d, %q", code, stderr.String(), c.want, want)
			}
		})
	}
}

func TestSignals(t *testing.T) {
	// A run under nohup, or after this one in the same process, begins with SIGHUP ignored.
	asked := make(chan os.Signal, 1)
	signal.Notify(asked, syscall.SIGHUP)
	signal.Stop(asked)
	for _, sent := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sent.String(), func(t *testing.T) {
			ended := false
			wait := &cobra.Command{Use: "wait", RunE: func(c *cobra.Command, _ []string) error {
				if err := syscall.Kill(syscall.Getpid(), sent); err != nil {
					return err
				}
				<-c.Context().Done()
				ended = true
				return nil
			}}
			root := New("house", "Do a house", "Do a house.", wait)
			defer func(was []string) { os.Args = was }(os.Args)
			os.Args = []string{"house", "wait"}
			if code := Main(root, ""); code != 0 || !ended {
				t.Error(code, ended)
			}
		})
	}
	signal.Ignore(syscall.SIGHUP)
	defer signal.Reset(syscall.SIGHUP)
	if got := ends(); slices.Contains(got, os.Signal(syscall.SIGHUP)) {
		t.Errorf("under nohup %v end it", got)
	}
}

func TestExits(t *testing.T) {
	const want = "Paint a wall.\n\nExit codes:\n  0   it is dry\n  2   usage error: a bad flag or argument\n" +
		"  5   internal error\n  10  it is wet"
	root := testProgram(nil)
	if c, _, err := root.Find([]string{"paint"}); err != nil || c.Long != want {
		t.Errorf("%v, it says %q", err, c.Long)
	}
	pages, err := Reference(root)
	const table = "\n## `house paint`\n\n| Code | Meaning |\n| ---- | ------- |\n| 0 | it is dry |\n" +
		"| 2 | usage error: a bad flag or argument |\n| 5 | internal error |\n| 10 | it is wet |\n"
	if err != nil || !strings.Contains(pages["exit-codes.md"], table) {
		t.Errorf("%v, the codes are %s", err, pages["exit-codes.md"])
	}
	if !strings.Contains(pages["cli.md"], "\n## `house paint`\n\n```text\n"+want+"\n\nUsage:\n  house paint WALL [flags]\n") {
		t.Errorf("the help is %s", pages["cli.md"])
	}
}

// The scripts are read by the shells themselves, where they are here.
func TestCompletion(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			var script bytes.Buffer
			code := Run(t.Context(), testProgram(nil), []string{"completion", shell}, &script, io.Discard)
			if code != exitcode.Done || !strings.Contains(script.String(), "house") {
				t.Fatal(code, script.String())
			}
			if _, err := exec.LookPath(shell); err != nil {
				t.Skip(err)
			}
			cmd := exec.CommandContext(context.WithoutCancel(t.Context()), shell, "-n")
			cmd.Stdin = &script
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v: %s", err, out)
			}
		})
	}
}

func TestVersion(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	for _, c := range []struct{ module, commit, modified, want string }{
		{"v0.6.0", commit, "false", "v0.6.0-0123456"},
		{"v0.6.0+dirty", commit, "true", "v0.6.0-0123456-dirty"},
		{"v0.6.1-0.20261224000000-0123456789ab", commit, "false", "0123456"},
		{"v0.0.0-20261224000000-0123456789ab+dirty", commit, "true", "0123456-dirty"},
		{"(devel)", commit, "false", "0123456"},
		{"v0.6.0", "", "", "v0.6.0"},
		{"v0.6.1-0.20261224000000-0123456789ab", "", "", "v0.6.1-0.20261224000000-0123456789ab"},
		{"(devel)", "", "", "unknown"},
		{"", "", "", "unknown"},
	} {
		info := &debug.BuildInfo{Main: debug.Module{Version: c.module}}
		if c.commit != "" {
			info.Settings = []debug.BuildSetting{{Key: "vcs.revision", Value: c.commit}, {Key: "vcs.modified", Value: c.modified}}
		}
		if got := versionOf(info); got != c.want {
			t.Errorf("%+v is %q, want %q", c, got, c.want)
		}
	}
	if got := versionOf(nil); got != "unknown" {
		t.Errorf("nothing is %q", got)
	}
	defer func(was string, args []string) { stamped, os.Args = was, args }(stamped, os.Args)
	const stamp = "v0.6.0-0123456"
	os.Args = []string{"house", "doors", "shut"}
	if code := Main(testProgram(nil), stamp); code != 0 || Version() != stamp {
		t.Errorf("%d, the stamp %s is %q", code, stamp, Version())
	}
}

func TestInside(t *testing.T) {
	const module = "example.org/rooms/plumbing"
	of := func(m debug.Module) *debug.BuildInfo {
		return &debug.BuildInfo{Deps: []*debug.Module{{Path: "example.org/other", Version: "v9.9.9"}, &m}}
	}
	for _, c := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"a release", of(debug.Module{Path: module, Version: "v0.1.0"}), "v0.1.0"},
		{"a directory", of(debug.Module{Path: module, Version: "v0.0.0",
			Replace: &debug.Module{Path: "../plumbing"}}), "unknown"},
		{"a directory by Go's name for it", of(debug.Module{Path: module, Version: "(devel)"}), "unknown"},
		{"another release in its place", of(debug.Module{Path: module, Version: "v0.1.0",
			Replace: &debug.Module{Path: module, Version: "v0.2.0"}}), "v0.2.0"},
		{"none", of(debug.Module{Path: "example.org/rooms"}), "unknown"},
		{"nothing", nil, "unknown"},
	} {
		if got := versionIn(c.info, module); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	for _, args := range []string{"version", "--version"} {
		var stdout bytes.Buffer
		code := Run(t.Context(), Inside(testProgram(nil), module), []string{args}, &stdout, io.Discard)
		if want := Version() + "\nplumbing unknown\n"; code != exitcode.Done || stdout.String() != want {
			t.Errorf("%s: %d, %q, want %q", args, code, stdout.String(), want)
		}
	}
}

// TestSecondSignal runs itself as a program that is asked to end, whose clean-up hangs or gets the signal again.
func TestSecondSignal(t *testing.T) {
	const child = "PROGRAM_TEST_CLEANUP"
	if cleanup := os.Getenv(child); cleanup != "" {
		patience = 0
		if cleanup == "repeated" {
			patience = time.Hour
		}
		parent := os.Getppid()
		wait := &cobra.Command{Use: "wait", RunE: func(c *cobra.Command, _ []string) error {
			fmt.Println("begun")
			<-c.Context().Done()
			for range 20 { // the first of them may still find the program asking for signals, whatever it does
				if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil || cleanup == "hangs" {
					break
				}
				time.Sleep(time.Millisecond)
			}
			for cleanup == "hangs" && os.Getppid() == parent {
				time.Sleep(time.Millisecond)
			}
			return nil
		}}
		os.Args = []string{"house", "wait"}
		os.Exit(Main(New("house", "Do a house", "Do a house.", wait), ""))
	}
	for cleanup, want := range map[string]syscall.Signal{"hangs": syscall.SIGTERM, "repeated": -1} {
		t.Run(cleanup, func(t *testing.T) {
			c := exec.Command(os.Args[0], "-test.run=^TestSecondSignal$") //nolint:gosec // it is this test
			c.Env = append(os.Environ(), child+"="+cleanup)
			out, err := c.StdoutPipe()
			if err = errors.Join(err, c.Start()); err != nil {
				t.Fatal(err)
			}
			if said := bufio.NewScanner(out); !said.Scan() || said.Text() != "begun" {
				t.Errorf("%q", said.Text())
			}
			ended := make(chan error)
			go func() { ended <- c.Wait() }()
			_ = c.Process.Signal(syscall.SIGTERM)
			for running := true; running; {
				select {
				case <-ended:
					running = false
				case <-time.After(time.Millisecond):
					if cleanup == "hangs" {
						_ = c.Process.Signal(syscall.SIGTERM)
					}
				}
			}
			if s := c.ProcessState.Sys().(syscall.WaitStatus); s.Signal() != want || want < 0 && s.ExitStatus() != 0 {
				t.Errorf("signal %v, exit status %d", s.Signal(), s.ExitStatus())
			}
		})
	}
}

func TestFailure(t *testing.T) {
	args, out := os.Args, os.Stderr
	defer func() { os.Args, os.Stderr = args, out }()
	os.Stderr = nil
	for _, c := range []struct {
		err  error
		want string // "" for no error
	}{{errors.New("torn"), "internal error: torn"}, {nil, ""}} {
		os.Args = []string{"house", "paint", "wall", "--colour", "red"}
		code := Main(testProgram(c.err), "")
		got := ""
		if err := Failure(); err != nil {
			got = err.Error()
		}
		if got != c.want || (code == 0) != (c.want == "") {
			t.Errorf("after %d the failure is %q, want %q", code, got, c.want)
		}
	}
}
