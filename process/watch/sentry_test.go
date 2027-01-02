// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/clock/clocktest"
	"github.com/sineferro/libhootl/net/sentry/sentrytest"
	"github.com/sineferro/libhootl/process/caught"
	"github.com/sineferro/libhootl/process/crash"
)

// canary is in everything that must not be sent.
const canary = "canary"

// sent returns the requests that the Sentry has, which are all that it gets once its sender has ended.
func sent(s *sentrytest.Server) (all []sentrytest.Request) {
	for len(s.Got) > 0 {
		all = append(all, <-s.Got)
	}
	return all
}

// watched is the watcher of a program lamp v1.2.3 that writes rest after its settings.
func watched(t *testing.T, s settings, rest string, kills ...uint64) {
	t.Helper()
	s.Program, s.Version = "lamp", "v1.2.3"
	text := string(line(word{Settings: &s})) + rest
	clk := clocktest.NewStepping(epoch)
	watch(strings.NewReader(text), clk, func() uint64 {
		if len(kills) == 0 {
			return 0
		}
		n := kills[0]
		kills = kills[1:]
		return n
	})
}

// A crash text with a canary in the value of the panic, in the arguments and in the directory.
const stack = `
goroutine 1 [running]:
main.(*Core).post(0xc0ffee, {0xcafe, 0x7})
	/home/canary/src/x/core.go:12 +0x1d
main.main()
	/home/canary/src/x/main.go:5 +0x2
`

const posted = `"stacktrace":{"frames":[{"function":"main","module":"main","filename":"main/main.go","lineno":5,"in_app":true},` +
	`{"function":"(*Core).post","module":"main","filename":"main/core.go","lineno":12,"in_app":true}]},`

func event(level, handled, kind, apart, value, stack string) string {
	if value != "" {
		value = `"value":"` + value + `",`
	}
	return `{"environment":"lab","event_id":"ID","fingerprint":["` + kind + `","` + apart + `"],"level":"` + level +
		`","platform":"go","release":"lamp@v1.2.3","sdk":{"name":"sentry.go","version":"SDK"},` +
		`"tags":{"go":"GO","goarch":"GOARCH","goos":"GOOS","program":"lamp"},"timestamp":"2030-01-01T00:00:00Z","user":{},` +
		`"exception":[{"type":"` + kind + `",` + value + stack + `"mechanism":{"type":"generic","handled":` + handled +
		`,"exception_id":0}}]}`
}

// What is sent for each kind of event, and that for the other ends nothing is.
func TestSentry(t *testing.T) {
	atPost := func(level, handled, kind string) string {
		return event(level, handled, kind, "main.(*Core).post", "main.(*Core).post", posted)
	}
	crashed := func(first string) string { return first + "\n" + stack }
	ended := func(code int) string {
		return string(line(word{End: &end{Code: code, Error: canary + " of the error"}}))
	}
	of := func(kind crash.Kind) string {
		c := caught.Caught{Kind: kind, Frames: []crash.Frame{
			{Package: "main", Function: "(*Core).post", File: "core.go", Line: 12},
			{Package: "main", Function: "main", File: "main.go", Line: 5}}}
		return string(line(word{Caught: &c}))
	}
	for name, c := range map[string]struct {
		rest  string
		kills []uint64
		want  []string
	}{
		"panic": {rest: crashed("panic: " + canary), want: []string{atPost("fatal", "false", "panic")}},
		"nil pointer": {rest: crashed("panic: runtime error: invalid memory address or nil pointer dereference " + canary),
			want: []string{atPost("fatal", "false", "nil pointer")}},
		"fatal error": {rest: stack, want: []string{atPost("fatal", "false", "fatal error")}},
		"quit":        {rest: crashed("SIGQUIT: quit"), want: []string{atPost("fatal", "false", "quit")}},
		"internal error": {rest: ended(5),
			want: []string{event("fatal", "false", "internal error", "lamp", "", "")}},
		"lack of memory": {kills: []uint64{0, 1},
			want: []string{event("fatal", "false", "lack of memory", "lamp", "", "")}},
		"caught, and done":   {rest: of(crash.Index) + ended(0), want: []string{atPost("error", "true", "index out of range")}},
		"done":               {rest: ended(0)},
		"failed":             {rest: ended(4)},
		"killed":             {},
		"failed, and killed": {rest: ended(3), kills: []uint64{0, 2}},
	} {
		s := sentrytest.Serve(t, "")
		watched(t, settings{DSN: s.DSN("7"), Environment: "lab"}, c.rest, c.kills...)
		var got []string
		for _, r := range sent(s) {
			got = append(got, r.Text)
			if strings.Contains(r.Raw, canary) || strings.Contains(r.Raw, "cafe") {
				t.Errorf("%s: a canary is sent:\n%s", name, r.Raw)
			}
		}
		var want []string
		for _, w := range c.want {
			want = append(want, sentrytest.Text(w))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: sent\n%q\nwant\n%q", name, got, want)
		}
	}
}

// Without a DSN a caught panic is passed over.
func TestSentryOff(t *testing.T) {
	c := caught.Caught{Kind: crash.Panic}
	watched(t, settings{}, string(line(word{Caught: &c}))+"panic: x\n")
}

// A Sentry that does not answer holds the watcher for 5 s and no longer, also for what was caught.
func TestSentryGivesUp(t *testing.T) {
	s := sentrytest.Silent(t)
	clk := clocktest.NewByHand(epoch)
	c := caught.Caught{Kind: crash.Panic}
	set := settings{Program: "lamp", DSN: s.DSN("7")}
	text := bytes.Join([][]byte{line(word{Settings: &set}), line(word{Caught: &c}), []byte("panic: x\n")}, nil)
	over := make(chan struct{})
	go func() { watch(bytes.NewReader(text), clk, none); close(over) }()
	<-s.Got
	<-s.Got                       // what was caught and the end do not wait for each other
	clk.AwaitArms(t, patience, 2) // one for what was caught, one for the end
	select {
	case <-over:
		t.Fatal("the watcher gave up at once")
	default:
	}
	clk.Ring(t, patience)
	clk.Ring(t, patience)
	<-over
}

// The program above and the Sentry do not wait for each other.
func TestSentryBesideTelling(t *testing.T) {
	above, s := sentrytest.Silent(t), sentrytest.Serve(t, "")
	set := settings{Program: "lamp", DSN: s.DSN("7"), URL: "http://" + above.Address + "/", Token: token}
	clk := clocktest.NewByHand(epoch)
	text := append(line(word{Settings: &set}), "panic: x\n"...)
	over := make(chan struct{})
	go func() { watch(bytes.NewReader(text), clk, none); close(over) }()
	// Neither answers before the other has its request: the program above never does.
	<-above.Got
	<-s.Got
	clk.Ring(t, patience)
	<-over
}

// The line of a panic that was caught is one write, and loses its outer frames to be so.
func TestCaughtLine(t *testing.T) {
	c := caught.Caught{Kind: crash.Panic}
	for i := range crash.MaxFrames {
		c.Frames = append(c.Frames, crash.Frame{Package: "github.com/a/" + strings.Repeat("b", 100), Function: "f", Line: i + 1})
	}
	b := caughtLine(c)
	var got []caught.Caught
	_, text := receive(bytes.NewReader(b), nil, func(c caught.Caught) { got = append(got, c) })
	if len(b) > maxWord || len(text) != 0 || len(got) != 1 || len(got[0].Frames) < 10 || got[0].Frames[0].Line != 1 {
		t.Errorf("%d bytes, %d of text, %+v", len(b), len(text), got)
	}
}

// The time at which the library sends says no time zone of the computer.
func TestWatcherTime(t *testing.T) {
	s := sentrytest.Serve(t, "")
	set := settings{Program: "lamp", DSN: s.DSN("7")}
	c := exec.CommandContext(t.Context(), os.Args[0], watcherArg)
	c.Env = []string{"TZ=Asia/Tokyo"}
	c.Stdin = bytes.NewReader(append(line(word{Settings: &set}), "panic: x\n"...))
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	if r := <-s.Got; !strings.Contains(r.Text, `"sent_at":"SENT"`) {
		t.Error(r.Text)
	}
}

func init() {
	// canaries ends as its first argument says, with a canary in all that it has.
	roles["canaries"] = func() (int, error) {
		switch os.Getenv(endVar) {
		case "internal":
			return 5, errorString(canary + " of the error")
		case "caught":
			for range 2 {
				func() {
					defer func() { caught.Panic(recover()) }()
					lost(0xcafecafecafe)
				}()
			}
			return 0, nil
		case "many":
			for _, f := range seventeen {
				func() {
					defer func() { caught.Panic(recover()) }()
					f()
				}()
			}
		case "quit":
			return self(syscall.SIGQUIT)
		}
		lost(0xcafecafecafe)
		return 0, nil
	}
}

const endVar = "WATCH_TEST_END"

type errorString string

func (e errorString) Error() string { return string(e) }

//go:noinline
func lost(number uint64) { panic(canary + " of the panic " + os.Getenv("CANARY")) }

var seventeen = []func(){
	func() { panic(1) }, func() { panic(2) }, func() { panic(3) }, func() { panic(4) }, func() { panic(5) },
	func() { panic(6) }, func() { panic(7) }, func() { panic(8) }, func() { panic(9) }, func() { panic(10) },
	func() { panic(11) }, func() { panic(12) }, func() { panic(13) }, func() { panic(14) }, func() { panic(15) },
	func() { panic(16) }, func() { panic(17) },
}

// ran runs the program of the role canaries to its end, in a directory whose name is a canary.
func ran(t *testing.T, s *sentrytest.Server, how string) string {
	t.Helper()
	c := as(t, "canaries", "LAMP_SENTRY_DSN="+s.DSN("7"), endVar+"="+how, "CANARY="+canary+" of the environment")
	dir := t.TempDir() + "/" + canary
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	c.Dir = dir
	var stderr strings.Builder
	c.Stderr = &stderr
	_ = c.Run()
	return stderr.String()
}

// A whole program, its crash and its panics: nothing of its words, its arguments, its computer or its directories is sent.
func TestSentryOfAProgram(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	_, here, _, _ := runtime.Caller(0)
	source := here[:strings.LastIndexByte(here, '/')]
	for how, want := range map[string][]string{
		"panic":    {`"type":"panic","value":"watch.lost"`},
		"quit":     {`"type":"quit"`},
		"internal": {`"type":"internal error","mechanism"`},
		"caught":   {`"type":"panic","value":"watch.lost","stacktrace"`},
		// 16 of the 17 panics that it catches, and its end.
		"many": append(slices.Repeat([]string{`"handled":true`}, 16), `"handled":false`),
	} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := sentrytest.Serve(t, "")
			stderr := ran(t, s, how)
			if !strings.Contains(stderr, "lamp: crashes and internal errors go to Sentry at 127.0.0.1:") ||
				!strings.Contains(stderr, ", as LAMP_SENTRY_DSN says\n") || strings.Contains(stderr, "public") {
				t.Errorf("stderr is %.500q", stderr)
			}
			var got []sentrytest.Request
			for range want {
				select {
				case r := <-s.Got:
					got = append(got, r)
				case <-t.Context().Done():
					t.Fatalf("%d of %d requests came", len(got), len(want))
				}
			}
			// What was caught and the end are sent side by side: the end is put last.
			slices.SortStableFunc(got, func(a, b sentrytest.Request) int {
				end := func(r sentrytest.Request) int {
					return strings.Count(r.Text, `"handled":false`)
				}
				return end(a) - end(b)
			})
			for i, r := range got {
				if !strings.Contains(r.Text, want[i]) {
					t.Errorf("request %d is\n%s\nwant %s", i, r.Text, want[i])
				}
				for _, not := range []string{canary, "cafecafe", source, os.TempDir(), host} {
					if strings.Contains(r.Raw, not) {
						t.Errorf("%q is sent:\n%s", not, r.Raw)
					}
				}
			}
		})
	}
}
