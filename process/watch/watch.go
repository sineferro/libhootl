// SPDX-License-Identifier: BSD-3-Clause

// Package watch tells somebody how a program ended. If a switch asks for it, the program starts a second process of its own
// binary, the watcher, which outlives it. A pipe goes from the program to the watcher. The program writes on it what it returned,
// Go's runtime writes on it the text of a crash, and its end is the end of the program. Then the watcher sends the message of
// package ended. With a Sentry's DSN it tells that too, of crashes, of internal errors and of the panics that the program
// catches and tells package caught of, without any of their words.
//
// All is off unless a variable of the environment asks for it. The names begin with the name of the program, as LAMP_TELL.
//
// End the main function with Run:
//
//	func main() {
//		os.Exit(watch.Run("lamp", stamped, func() (int, error) { return program.Main(root(), stamped), program.Failure() }))
//	}
//
// A program that calls group.Reaper does so before Run.
//
// The end of process 1 of a container ends all others in it, the watcher too. So a program that is process 1 and has something
// to tell starts itself once more, and is only the init of that: it hands signals on, reaps, ends as the program did, and stays
// up to 5 s for the watcher. The exit code is then that of the program, or 128 and the signal that ended it. Where process 1
// leads the session of a terminal, as under docker run -it, the program gets the terminal's foreground, so that what is typed
// signals it once.
package watch

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"github.com/sineferro/libhootl/api/ended"
	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/process/caught"
)

// watcherArg is the only argument of a process that is a watcher. It is no variable of the environment, as the program would
// inherit that.
const watcherArg = "--hootl-watcher"

// maxWord is the most bytes of a line that the program writes while it runs, so that Linux writes it whole.
const maxWord = 4000

// word is a line of the program to its watcher.
type word struct {
	Settings *settings      `json:"settings,omitzero"`
	Caught   *caught.Caught `json:"caught,omitzero"`
	End      *end           `json:"end,omitzero"`
}

type settings struct {
	Program     string `json:"program"`
	Version     string `json:"version"`
	URL         string `json:"url"`
	Token       string `json:"token"`
	CA          string `json:"ca"` // PEM
	DSN         string `json:"dsn"`
	Environment string `json:"environment"`
	Core        bool   `json:"core"` // a crash ends the program by SIGABRT, and not with a code

	Profiles bool `json:"-"` // for the program itself, the watcher has no use for it
}

type end struct {
	Code  int    `json:"code"`
	Error string `json:"error"`
}

var clocked = clock.Real // a test gives process 1 a driven clock

var profiles bool // what Profiles returns, set before the program's function is called

// Profiles says whether the switch NAME_PROFILES asks for profiles, for endpoint.Config.Profiles. It is set once Run calls
// the program's function.
func Profiles() bool { return profiles }

// Help is the text about the switches, for the help of the root command of the program name.
func Help(name string) string {
	return strings.ReplaceAll(`All of these are off unless set. Nothing is sent to anybody without them.
  NAME_TELL        the URL that is told how the program ended, http:// only for a loopback address
  NAME_TELL_TOKEN  the bearer token for it
  NAME_TELL_CA     a PEM file to trust for that URL, in place of what the system trusts
  NAME_SENTRY_DSN  the DSN of a Sentry, which gets crashes and internal errors, without their words
  NAME_SENTRY_ENVIRONMENT  program, lab or test
  NAME_PROFILES    yes: Go's profiles at /debug/pprof/ of the operator API, for its full token alone
Behind another init in a container (docker run --init, a shell) nobody is told: leave that init out.`, "NAME_", prefix(name))
}

// Run is the end of a main function. If this process was started as a watcher, it does that work and returns 0. Otherwise it
// reads the switches of the program name, calls f, and returns the exit code of f. A wrong switch gives the code of a usage
// error, and f is not called.
//
// stamp is the version that the linker wrote, as for program.Main. f returns the exit code, and the error with which the program
// ends, nil for none. The error is told only to the address of NAME_TELL.
func Run(name, stamp string, f func() (int, error)) int {
	if len(os.Args) == 2 && os.Args[1] == watcherArg {
		serve(os.Stdin)
		return 0
	}
	from := handed(name)
	env := os.Environ() // with the switches, which read takes out
	s, on, err := read(name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
		return int(exitcode.Usage)
	}
	var tell func(end)
	switch {
	case !on:
	case os.Getpid() == 1:
		code, err := first(env, prefix(name)+watchedVar, clocked())
		if err == nil {
			return code
		}
		fmt.Fprintf(os.Stderr, "%s: nobody is told how it ends: %v\n", name, err)
	default:
		s.Program, s.Version = name, stamp
		if s.Version == "" {
			s.Version = program.Version()
		}
		s.Core = os.Getenv("GOTRACEBACK") == "crash"
		tell = start(s, from)
	}
	if profiles = s.Profiles; profiles {
		fmt.Fprintf(os.Stderr, "%s: the operator API serves profiles at %s, as %s says\n", name, "/debug/pprof/",
			prefix(name)+profilesSwitch)
	}
	code, err := f()
	if tell != nil {
		e := end{Code: code}
		if err != nil {
			e.Error = cut(err.Error(), ended.MaxError)
		}
		tell(e)
	}
	return code
}

// start returns what writes the last word to the watcher, or nil if there is none. It starts one, unless pipe already leads to
// the watcher that process 1 has started.
func start(s settings, pipe *os.File) func(end) {
	if pipe == nil {
		var err error
		if pipe, _, err = watcher(); err != nil {
			fmt.Fprintf(os.Stderr, "%s: the watcher did not start, so nobody is told how it ends: %v\n", s.Program, err)
			return nil
		}
	}
	// This may wait for the watcher, as a certificate may not fit into the pipe. A watcher that has died fails the write.
	_, _ = pipe.Write(line(word{Settings: &s}))
	if err := debug.SetCrashOutput(pipe, debug.CrashOptions{}); err != nil {
		fmt.Fprintf(os.Stderr, "%s: a crash will not be told: %v\n", s.Program, err)
	}
	// From here on no write waits: a watcher that is stopped must not hold up the end. Fd makes the pipe blocking, so the
	// order matters, and Fd is not called again.
	fd := int(pipe.Fd())
	if err := syscall.SetNonblock(fd, true); err != nil {
		fmt.Fprintf(os.Stderr, "%s: a stopped watcher may hold up the end: %v\n", s.Program, err)
	}
	var writing sync.Mutex // a pipe of macOS takes a long line in pieces
	say := func(b []byte) {
		writing.Lock()
		defer writing.Unlock()
		for {
			if _, err := syscall.Write(fd, b); err != syscall.EINTR {
				break
			}
		}
		runtime.KeepAlive(pipe)
	}
	if s.URL != "" {
		u, _ := address(s.URL) // read has checked it
		fmt.Fprintf(os.Stderr, "%s: how it ends is told to %s, as %s%s says\n", s.Program, u.Host, prefix(s.Program), tellSwitch)
	}
	if s.DSN != "" {
		u, _ := address(s.DSN)
		fmt.Fprintf(os.Stderr, "%s: crashes and internal errors go to Sentry at %s, as %s%s says\n", s.Program, u.Host,
			prefix(s.Program), dsnSwitch)
		caught.Tell(func(c caught.Caught) { say(caughtLine(c)) })
	}
	return func(e end) { say(lastWord(e)) }
}

// caughtLine is the line of c, with as many of its frames, from the innermost on, as one write of maxWord bytes takes.
func caughtLine(c caught.Caught) []byte {
	b := line(word{Caught: &c})
	for len(b) > maxWord && len(c.Frames) > 0 {
		c.Frames = c.Frames[:len(c.Frames)-1]
		b = line(word{Caught: &c})
	}
	return b
}

// lastWord is the line of e, with as much of its error as one write of maxWord bytes takes.
func lastWord(e end) []byte {
	b := line(word{End: &e})
	for len(b) > maxWord {
		e.Error = cut(e.Error, len(e.Error)/2)
		b = line(word{End: &e})
	}
	return b
}

// watcher starts this program again as a watcher, and returns the pipe to it and its process ID. It is in a session of its own,
// so that no signal of a terminal or a group reaches it, and holds no file and no directory of the program.
func watcher() (*os.File, int, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, 0, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, 0, err
	}
	defer read.Close()
	c := exec.Command(path, watcherArg) //nolint:gosec // it is this program itself
	c.Stdin, c.Dir, c.Env = read, "/", []string{}
	for _, name := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "HTTPS_PROXY", "NO_PROXY"} {
		if value, is := os.LookupEnv(name); is {
			c.Env = append(c.Env, name+"="+value)
		}
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		write.Close()
		return nil, 0, err
	}
	// Nothing waits for the watcher: with a goroutine that does, Go would not find a deadlock of a program any more. A watcher
	// that is killed stays a zombie until the program ends.
	pid := c.Process.Pid // Release forgets it
	_ = c.Process.Release()
	return write, pid, nil
}

// line is the line of a word. The texts in it are valid UTF-8, so it can always be written.
func line(w word) []byte {
	b, err := json.Marshal(w)
	if err != nil {
		panic(err)
	}
	return append(b, '\n')
}

// cut makes text valid UTF-8 of at most most bytes.
func cut(text string, most int) string {
	text = strings.ToValidUTF8(text, "?")
	if len(text) <= most {
		return text
	}
	for most > 0 && !utf8.RuneStart(text[most]) {
		most--
	}
	return text[:most]
}
