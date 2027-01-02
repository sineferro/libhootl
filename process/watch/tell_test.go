// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"bytes"
	"crypto/tls"
	"encoding/json/v2"
	"encoding/pem"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/api/ended"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/clocktest"
	"github.com/sineferro/libhootl/process/caught"
	"github.com/sineferro/libhootl/process/crash"
)

var epoch = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

// pipeOf is what a program whose address is url writes, and then rest.
func pipeOf(url, rest string) io.Reader {
	s := settings{Program: "lamp", Version: "v1.2.3", URL: url, Token: token}
	return strings.NewReader(string(line(word{Settings: &s})) + rest)
}

func none() uint64 { return 0 }

// A refusal is the answer. Without one the same message is sent again.
func TestTellAgain(t *testing.T) {
	for name, c := range map[string]struct {
		answers []int // 0 for none
		asked   int
	}{
		"answered": {[]int{204}, 1},
		"refused":  {[]int{401, 204}, 1},
		"dropped":  {[]int{0, 204}, 2},
		"gateway":  {[]int{502, 204}, 2},
	} {
		var ids []string
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var e ended.Ended
			b, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(b, &e); err != nil {
				t.Error(err)
			}
			ids = append(ids, e.ID)
			if answer := c.answers[min(len(ids), len(c.answers))-1]; answer != 0 {
				w.WriteHeader(answer)
				return
			}
			panic(http.ErrAbortHandler)
		}))
		watch(pipeOf(s.URL, ""), clock.Real(), none)
		s.Close()
		if len(ids) != c.asked || ids[0] != ids[len(ids)-1] {
			t.Errorf("%s: asked with the ids %v, want %d times the same", name, ids, c.asked)
		}
	}
}

// A program above that does not answer holds the watcher for 5 s and no longer.
func TestTellGivesUp(t *testing.T) {
	asked, gone := make(chan struct{}), make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // only then does the server see that the client goes
		close(asked)
		<-r.Context().Done()
		close(gone)
	}))
	defer s.Close()
	clk := clocktest.NewByHand(epoch)
	over := make(chan struct{})
	go func() { watch(pipeOf(s.URL, ""), clk, none); close(over) }()
	<-asked
	clk.AwaitArms(t, patience, 1)
	select {
	case <-over:
		t.Fatal("the watcher gave up at once")
	default:
	}
	clk.Ring(t, patience)
	<-over
	<-gone
}

func TestTellTLS(t *testing.T) {
	told := 0
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { told++ }))
	s.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	s.Config.ErrorLog = quiet(t)
	s.StartTLS()
	defer s.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	if err := os.WriteFile(ca, block, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LAMP_TELL", s.URL)
	t.Setenv("LAMP_TELL_TOKEN", token)
	t.Setenv("LAMP_TELL_CA", ca)
	set, on, err := read("lamp")
	if err != nil || !on {
		t.Fatal(on, err)
	}
	watch(bytes.NewReader(line(word{Settings: &set})), clock.Real(), none)
	if told != 1 {
		t.Errorf("told %d times over TLS with the certificate", told)
	}
}

// The end of the pipe says the rest: a crash counts before a word, and the kernel's kills are those of the run.
func TestWatch(t *testing.T) {
	var got []ended.Ended
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e ended.Ended
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &e); err != nil {
			t.Error(err)
		}
		got = append(got, e)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer s.Close()
	clk := clocktest.NewStepping(epoch)
	kills := []uint64{2, 5}
	rest := string(line(word{End: &end{Code: 0}})) + "panic: late\n"
	watch(pipeOf(s.URL, rest), clk, func() uint64 { n := kills[0]; kills = kills[1:]; return n })
	if len(got) != 1 || got[0].Reason != ended.Crashed || got[0].Error != "panic: late" || got[0].Stack != "panic: late\n" ||
		got[0].MemoryKills != 3 || !got[0].Began.Equal(epoch) || !got[0].At.Equal(epoch) {
		t.Errorf("told %+v", got)
	}
	// Somebody who starts a watcher by hand gives it no settings.
	watch(strings.NewReader("panic: nobody\n"), clk, none)
	if len(got) != 1 {
		t.Errorf("without settings %+v was told", got[1:])
	}
}

func TestHow(t *testing.T) {
	// With GOTRACEBACK=crash Go ends a crash by a signal: there is no code to tell.
	if e := how(nil, []byte("panic: x\n"), true); e.Reason != ended.Crashed || e.Code != nil {
		t.Errorf("%+v", e)
	}
	// A cut must not split a character, as JSON takes whole ones only.
	if got := cut("a\u00e9", 2); got != "a" {
		t.Errorf("cut gives %q", got)
	}
}

// A longer write may be torn by a crash. JSON makes six bytes of a control character.
func TestLastWord(t *testing.T) {
	b := lastWord(end{Code: 6, Error: strings.Repeat("\x01", ended.MaxError)})
	if last, _ := receive(bytes.NewReader(b), nil, nil); len(b) > maxWord || last == nil || last.Code != 6 || last.Error == "" {
		t.Errorf("the last word has %d bytes: %+v", len(b), last)
	}
}

func FuzzReceive(f *testing.F) {
	s := settings{Program: "lamp"}
	f.Add(append(line(word{Settings: &s}), line(word{End: &end{Code: 1}})...))
	f.Add([]byte("{}\n\ngoroutine 1 [running]:\n"))
	f.Add([]byte("{\"settings\":{}}"))
	f.Add(caughtLine(caught.Caught{Kind: crash.Panic, Frames: []crash.Frame{{Function: "panic"}}}))
	f.Add(bytes.Repeat([]byte("{}\n"), 40))
	f.Add(bytes.Repeat([]byte("x"), 3*maxCrash))
	f.Fuzz(func(t *testing.T, b []byte) {
		r := bytes.NewReader(b)
		began := 0
		_, text := receive(r, func(settings) { began++ }, func(caught.Caught) {})
		if r.Len() != 0 || len(text) > maxCrash || began > 1 || !bytes.Contains(b, text) {
			t.Fatalf("%d bytes left, %d of text, began %d times", r.Len(), len(text), began)
		}
	})
}

func quiet(t *testing.T) *log.Logger { return log.New(t.Output(), "", 0) }
