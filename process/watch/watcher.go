// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/sineferro/libhootl/api/client"
	"github.com/sineferro/libhootl/api/ended"
	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/duration"
	"github.com/sineferro/libhootl/net/sentry"
	"github.com/sineferro/libhootl/process/caught"
	"github.com/sineferro/libhootl/process/crash"
)

const (
	maxWords = 32       // lines that are taken as words of the program
	maxCrash = 64 << 10 // bytes of a crash text that are kept, and of one word
	// maxDescriptor is above the descriptors that are looked at for one that was inherited.
	maxDescriptor = 1 << 16

	// patience is how long the watcher tries to tell, after the end of the program.
	patience = 5 * time.Second
	again    = 250 * time.Millisecond

	goExit = 2 // the code with which Go ends a crash
	// unsaid stands for the words of a fatal error, which are not in the crash text.
	unsaid = "a fatal error of the Go runtime: its words are on stderr alone"
)

// serve is the watcher.
func serve(pipe io.Reader) {
	// A service manager sends these to all processes of a program, and this one has to outlive it. First, as the next takes some
	// milliseconds where a process may have many files open.
	signal.Ignore(syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	closeInherited()      // before anything of the watcher's own is opened
	time.Local = time.UTC // a Sentry is told the local time of the sender, and need not learn where that is
	watch(pipe, clock.Real(), memoryKills)
}

// closeInherited closes what the program was handed, as by a shell or flock, and has handed on: the watcher may live on for a
// while, and would hold a lock or the end of somebody's pipe. All that Go opens is closed on exec, so it was not open before.
func closeInherited() {
	most := uint64(maxDescriptor)
	var limit syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit) == nil {
		most = min(most, uint64(limit.Cur)) //nolint:unconvert // it is signed on some systems
	}
	for fd := 3; fd < int(most); fd++ {
		if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil && flags&unix.FD_CLOEXEC == 0 {
			_ = syscall.Close(fd)
		}
	}
}

// watch reads the pipe to its end, and then tells how the program ended. kills counts the processes that the kernel has ended
// for lack of memory.
func watch(pipe io.Reader, clk clock.Clock, kills func() uint64) {
	var s *settings
	var began time.Time
	var before uint64
	var all sync.WaitGroup
	defer all.Wait()
	last, text := receive(pipe, func(first settings) { s, began, before = &first, clk.Now(), kills() },
		func(c caught.Caught) {
			if s == nil || s.DSN == "" {
				return
			}
			// Sent at once, as the program may run for long, and beside the reading.
			of, at := *s, clk.Now()
			all.Go(func() {
				ctx, cancel := clock.WithTimeout(context.Background(), clk, patience)
				defer cancel()
				send(ctx, of, sentry.Event{At: at, Kind: c.Kind, Frames: c.Frames, Recovered: true})
			})
		})
	if s == nil {
		return
	}
	at := clk.Now()
	e := how(last, text, s.Core)
	e.ID, e.Program, e.Version = newID(), cut(s.Program, ended.MaxName), cut(s.Version, ended.MaxName)
	e.Began, e.At, e.Ran = began.UTC(), at.UTC(), duration.Of(at.Sub(began))
	if after := kills(); after > before {
		e.MemoryKills = after - before
	}
	ctx, cancel := clock.WithTimeout(context.Background(), clk, patience)
	defer cancel()
	all.Go(func() { report(ctx, *s, e) })
	if s.URL != "" {
		tellAbove(ctx, clk, *s, e)
	}
	all.Wait() // before the context of report is cancelled
}

// receive reads the pipe to its end: the words of the program, and what came in place of words. began is called with the
// settings as they arrive, and heard with each panic that was caught.
func receive(pipe io.Reader, began func(settings), heard func(caught.Caught)) (last *end, text []byte) {
	r := bufio.NewReaderSize(pipe, maxCrash)
	for range maxWords {
		line, err := r.ReadSlice('\n')
		var w word
		if err != nil || line[0] != '{' || json.Unmarshal(line, &w) != nil {
			text = bytes.Clone(line) // the crash text begins here
			break
		}
		switch {
		case w.Settings != nil && began != nil:
			began(*w.Settings)
			began = nil
		case w.Caught != nil && heard != nil:
			heard(*w.Caught)
		case w.End != nil:
			last = w.End
		}
	}
	rest, _ := io.ReadAll(io.LimitReader(r, int64(maxCrash-len(text))))
	text = append(text, rest...)
	_, _ = io.Copy(io.Discard, r) // the program must not wait for what is not kept
	return last, text
}

// how says how the program ended, from its last word and what came in place of words. A crash counts before a word, as a program
// can crash after it has returned.
func how(last *end, text []byte, core bool) (e ended.Ended) {
	switch {
	case len(bytes.TrimSpace(text)) > 0:
		e.Reason = ended.Crashed
		if !core {
			e.Code = new(goExit)
		}
		first := crash.Parse(text).First
		if first == "" {
			first = unsaid
		}
		e.Error, e.Stack = cut(first, ended.MaxError), cut(string(text), ended.MaxStack)
	case last == nil:
		e.Reason = ended.Killed
	default:
		e.Reason, e.Code, e.Error = ended.Failed, &last.Code, cut(last.Error, ended.MaxError)
		if last.Code == 0 {
			e.Reason = ended.Done
		}
	}
	return e
}

func newID() string {
	var b [ended.MaxID / 2]byte
	_, _ = rand.Read(b[:]) // it never fails
	return hex.EncodeToString(b[:])
}

// The kinds of an end that has no crash text.
const (
	internalError crash.Kind = "internal error" // an error that nobody gave an exit code
	lackOfMemory  crash.Kind = "lack of memory"
)

// report tells the Sentry of e, if e is an error of the program: a crash, an internal error, or a kill while the kernel ended
// processes of the cgroup for lack of memory. An end that somebody may have asked for is none.
func report(ctx context.Context, s settings, e ended.Ended) {
	what := sentry.Event{At: e.At}
	switch {
	case e.Reason == ended.Crashed:
		c := crash.Parse([]byte(e.Stack))
		what.Kind, what.Frames = c.Kind, c.Frames
	case e.Reason == ended.Killed && e.MemoryKills > 0:
		what.Kind = lackOfMemory
	case e.Reason == ended.Failed && *e.Code == int(exitcode.Internal):
		what.Kind = internalError
	default:
		return
	}
	send(ctx, s, what)
}

// send tells the Sentry of s, if it has one, of e. Nobody is told of a failure.
func send(ctx context.Context, s settings, e sentry.Event) {
	e.Program, e.Version, e.Environment = cut(s.Program, ended.MaxName), cut(s.Version, ended.MaxName), s.Environment
	_ = sentry.Send(ctx, s.DSN, e) // read has checked the DSN
}

// tellAbove sends e until it is answered or refused, or the time of ctx is up. Nobody is told of a failure: the one to tell is
// the one who did not answer.
func tellAbove(ctx context.Context, clk clock.Clock, s settings, e ended.Ended) {
	u, err := address(s.URL)
	if err != nil {
		return
	}
	config := client.Config{Address: u.Scheme + "://" + u.Host, Token: func() string { return s.Token }, Clock: clk}
	if s.CA != "" {
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM([]byte(s.CA))
		config.TLS = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	c, err := client.Dial(config)
	if err != nil {
		return
	}
	defer c.Close()
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	for {
		err := c.Do(ctx, client.Call{Method: http.MethodPost, Path: path, Query: u.Query(), Body: e}, nil)
		if _, refused := errors.AsType[*client.Refusal](err); err == nil || refused {
			return
		}
		if clock.Wait(ctx, clk, again) != nil {
			return
		}
	}
}
