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

	"github.com/sineferro/libhootl/api/client"
	"github.com/sineferro/libhootl/api/ended"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/duration"
	"github.com/sineferro/libhootl/process/crash"
)

const (
	maxWords = 32       // lines that are taken as words of the program
	maxCrash = 64 << 10 // bytes of a crash text that are kept, and of one word

	// patience is how long the watcher tries to tell, after the end of the program.
	patience = 5 * time.Second
	again    = 250 * time.Millisecond

	goExit = 2 // the code with which Go ends a crash
	// unsaid stands for the words of a fatal error, which are not in the crash text.
	unsaid = "a fatal error of the Go runtime: its words are on stderr alone"
)

// serve is the watcher.
func serve(pipe io.Reader) {
	// A service manager sends these to all processes of a program, and this one has to outlive it.
	signal.Ignore(syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	watch(pipe, clock.Real(), memoryKills)
}

// watch reads the pipe to its end, and then tells how the program ended. kills counts the processes that the kernel has ended
// for lack of memory.
func watch(pipe io.Reader, clk clock.Clock, kills func() uint64) {
	var s *settings
	var began time.Time
	var before uint64
	last, text := receive(pipe, func(first settings) { s, began, before = &first, clk.Now(), kills() })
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
	var all sync.WaitGroup
	all.Go(func() { report(ctx, *s, e) })
	if s.URL != "" {
		tellAbove(ctx, clk, *s, e)
	}
	all.Wait()
}

// receive reads the pipe to its end: the words of the program, and what came in place of words. began is called with the
// settings as they arrive.
func receive(pipe io.Reader, began func(settings)) (last *end, text []byte) {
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

// report is for what else takes word of an end, beside the address of the program above. Nothing does yet.
func report(context.Context, settings, ended.Ended) {}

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
