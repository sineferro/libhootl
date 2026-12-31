// SPDX-License-Identifier: BSD-3-Clause

package eventlog_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/api/eventlog"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/duration"
	"github.com/sineferro/libhootl/net/httpserver"
)

type event struct {
	Seq  uint64
	Text string
}

func number(e *event, seq uint64) { e.Seq = seq }

// numbered is a log that keeps so many events and got so many, each alone.
func numbered(keep, got int) *eventlog.Log[event] {
	l := eventlog.New(keep, number)
	for range got {
		l.Append(event{})
	}
	return l
}

func seqs(all []event) []uint64 {
	var are []uint64
	for _, e := range all {
		are = append(are, e.Seq)
	}
	return are
}

func TestAfter(t *testing.T) {
	for _, c := range []struct {
		name      string
		keep, got int
		after     uint64
		most      int
		want      []uint64
		next      uint64
		whole     bool
	}{
		{"an empty log", 4, 0, 0, 9, nil, 0, true},
		{"from the start", 4, 3, 0, 9, []uint64{1, 2, 3}, 3, true},
		{"from the middle", 4, 3, 1, 9, []uint64{2, 3}, 3, true},
		{"from the last", 4, 3, 3, 9, nil, 3, true},
		{"some of them", 4, 3, 0, 2, []uint64{1, 2}, 2, true},
		{"none of them", 4, 3, 1, 0, nil, 1, true},
		{"fewer than none", 4, 3, 1, -1, nil, 1, true},
		{"a full log", 4, 4, 0, 9, []uint64{1, 2, 3, 4}, 4, true},
		{"one that is not kept", 4, 5, 0, 9, []uint64{2, 3, 4, 5}, 5, false},
		{"just what is kept", 4, 5, 1, 9, []uint64{2, 3, 4, 5}, 5, true},
		{"far behind, and some of them", 4, 11, 2, 2, []uint64{8, 9}, 9, false},
		{"far behind, and none of them", 4, 11, 2, 0, nil, 7, false},
		{"within a log that went round", 4, 11, 8, 2, []uint64{9, 10}, 10, true},
		{"one alone is kept", 1, 3, 2, 9, []uint64{3}, 3, true},
		{"past the last", 4, 3, 4, 9, nil, 3, false},
		{"past the last of an empty log", 4, 0, 1, 9, nil, 0, false},
		{"far past the last", 4, 11, math.MaxUint64, 9, nil, 11, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := numbered(c.keep, c.got)
			if l.Last() != uint64(c.got) {
				t.Errorf("the last is %d of %d", l.Last(), c.got)
			}
			got := l.After(c.after, c.most)
			if !slices.Equal(seqs(got.Events), c.want) || got.Next != c.next || got.Whole != c.whole || got.Run != l.Run() {
				t.Errorf("it gives %+v, want %v, %d, %v of %s", got, c.want, c.next, c.whole, l.Run())
			}
		})
	}
}

func TestAppend(t *testing.T) {
	l := numbered(3, 1)
	mine := []event{{Text: "a"}, {Text: "b"}}
	if last := l.Append(mine...); last != 3 {
		t.Errorf("the last is %d", last)
	}
	if last := l.Append(); last != 3 {
		t.Errorf("after nothing more the last is %d", last)
	}
	if mine[0].Seq != 0 {
		t.Error("the caller's own were numbered")
	}
	all := l.After(1, 9).Events
	if want := []event{{2, "a"}, {3, "b"}}; !slices.Equal(all, want) {
		t.Errorf("it has %v, want %v", all, want)
	}
	all[0].Text = "another"
	if again := l.After(1, 1).Events; again[0].Text != "a" {
		t.Error("a reader changed what the log has")
	}
	// More at once than are kept.
	if last := l.Append(make([]event, 7)...); last != 10 {
		t.Errorf("the last is %d", last)
	}
	if got := l.After(3, 9); !slices.Equal(seqs(got.Events), []uint64{8, 9, 10}) || got.Next != 10 || got.Whole {
		t.Errorf("it gives %+v", got)
	}
}

func TestNewKeepsSome(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a log that keeps nothing was made")
		}
	}()
	eventlog.New(0, number)
}

func TestFollow(t *testing.T) {
	type answer struct {
		seqs  []uint64
		next  uint64
		whole bool
	}
	follow := func(ctx context.Context, l *eventlog.Log[event], after uint64) <-chan answer {
		got := make(chan answer, 1)
		go func() {
			all := l.Follow(ctx, after, 9)
			got <- answer{seqs(all.Events), all.Next, all.Whole}
		}()
		return got
	}
	is := func(t *testing.T, got <-chan answer, want answer) {
		t.Helper()
		synctest.Wait()
		select {
		case a := <-got:
			if !slices.Equal(a.seqs, want.seqs) || a.next != want.next || a.whole != want.whole {
				t.Errorf("it gives %v, want %v", a, want)
			}
		default:
			t.Error("it waits")
		}
	}
	waits := func(t *testing.T, got <-chan answer) {
		t.Helper()
		synctest.Wait()
		if len(got) != 0 {
			t.Fatalf("it gives %v", <-got)
		}
	}
	for name, of := range map[string]func(*testing.T){
		"what is there": func(t *testing.T) {
			is(t, follow(t.Context(), numbered(4, 2), 1), answer{[]uint64{2}, 2, true})
		},
		"what is there, though the context has ended": func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			is(t, follow(ctx, numbered(4, 2), 1), answer{[]uint64{2}, 2, true})
		},
		"what comes": func(t *testing.T) {
			l := numbered(4, 2)
			one, two := follow(t.Context(), l, 2), follow(t.Context(), l, 2)
			waits(t, one)
			l.Append()
			waits(t, one)
			l.Append(event{}, event{})
			is(t, one, answer{[]uint64{3, 4}, 4, true})
			is(t, two, answer{[]uint64{3, 4}, 4, true})
		},
		"the end of the context": func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			got := follow(ctx, numbered(4, 2), 2)
			waits(t, got)
			cancel()
			is(t, got, answer{nil, 2, true})
		},
		// Whose number is of another run would wait for as many events as that had.
		"a number past the last": func(t *testing.T) {
			is(t, follow(t.Context(), numbered(4, 2), 100), answer{nil, 2, false})
		},
	} {
		t.Run(name, func(t *testing.T) { synctest.Test(t, of) })
	}
}

// A reader that asks for none is not to turn round and round.
func TestFollowOfNone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := numbered(4, 2)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan uint64, 1)
		go func() {
			done <- l.Follow(ctx, 0, 0).Next
		}()
		synctest.Wait()
		cancel()
		if next := <-done; next != 0 {
			t.Errorf("it goes on from %d", next)
		}
	})
}

// Go sees the zero Query, and huma the tags. Both give the same number of events.
func TestTheUsualNumber(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, start := numbered(2000, 1500), time.Now()
		got, err := l.Answer(t.Context(), nil, eventlog.Query{Wait: duration.Of(time.Minute)})
		if err != nil || got.Next != 1000 || len(got.Events) != 1000 || !got.Whole || time.Since(start) != 0 {
			t.Errorf("the zero query gives %d events and goes on from %d, %v", len(got.Events), got.Next, err)
		}
		// No clock is the real one, which is that of the bubble here.
		got, err = l.Answer(t.Context(), nil, eventlog.Query{After: 1500, Wait: duration.Of(time.Minute)})
		if err != nil || got.Next != 1500 || time.Since(start) != time.Minute {
			t.Errorf("after %s it goes on from %d, %v", time.Since(start), got.Next, err)
		}
	})
	if f, _ := reflect.TypeFor[eventlog.Query]().FieldByName("Max"); f.Tag.Get("default") != "1000" {
		t.Errorf("the default of an API is %q", f.Tag.Get("default"))
	}
}

// Each start of a program is another run.
func TestRun(t *testing.T) {
	one, two := numbered(4, 0), numbered(4, 0)
	if one.Run() == "" || one.Run() == two.Run() {
		t.Errorf("two logs are of the runs %q and %q", one.Run(), two.Run())
	}
}

// The JSON is what clients of several programs read. A list without events is no null.
func TestJSON(t *testing.T) {
	l := numbered(4, 2)
	for after, want := range map[uint64]string{
		1: `{"run":"` + l.Run() + `","changes":[{"Seq":2,"Text":""}],"seq":2,"whole":true}`,
		2: `{"run":"` + l.Run() + `","changes":[],"seq":2,"whole":true}`,
	} {
		if b, err := json.Marshal(l.After(after, 9)); err != nil || string(b) != want {
			t.Errorf("after %d it is %s, %v; want %s", after, b, err, want)
		}
	}
}

func TestAnswer(t *testing.T) {
	const minute = time.Minute
	for _, c := range []struct {
		name  string
		after uint64
		wait  time.Duration
		takes time.Duration
	}{
		{"what is there", 1, minute, 0},
		{"no wait", 2, 0, 0},
		{"a wait", 2, 20 * time.Second, 20 * time.Second},
		{"the longest", 2, minute, minute},
		{"another run", 9, minute, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, start := numbered(4, 2), time.Now()
				got, err := l.Answer(t.Context(), nil, // which is the real clock
					eventlog.Query{After: c.after, Max: 9, Wait: duration.Of(c.wait)})
				if took := time.Since(start); err != nil || took != c.takes || got.Next != 2 || got.Whole != (c.after < 9) {
					t.Errorf("after %s it gives %+v, %v", took, got, err)
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		l, start := numbered(4, 2), time.Now()
		time.AfterFunc(time.Second, func() { l.Append(event{}, event{}) })
		got, err := l.Answer(t.Context(), clock.Real(), eventlog.Query{After: 2, Max: 1, Wait: duration.Of(minute)})
		if took := time.Since(start); err != nil || took != time.Second || got.Next != 3 || len(got.Events) != 1 {
			t.Errorf("after %s it gives %+v, %v", took, got, err)
		}
	})
}

// An answer gives back the place in which it waited. This server has one, and more clients wait in turn.
func TestAnswersInTurn(t *testing.T) {
	socket, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l, clk := numbered(4, 2), clock.NewDriven(time.Unix(0, 0))
	go httpserver.Serve(t.Context(), socket, httpserver.Config{Clients: 2,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := l.Answer(r.Context(), clk, eventlog.Query{After: l.Last(), Wait: duration.Of(time.Minute)}); err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		})})
	for range 3 {
		answer := make(chan int, 1)
		go func() {
			r, err := http.Get("http://" + socket.Addr().String())
			if err != nil {
				t.Error(err)
				close(answer)
				return
			}
			r.Body.Close()
			answer <- r.StatusCode
		}()
		if err := clk.BlockUntil(1, 10*time.Second); err != nil {
			t.Error("the client does not wait")
		}
		l.Append(event{})
		if got := <-answer; got != http.StatusOK {
			t.Fatalf("a client that comes after another has waited is answered with %d", got)
		}
	}
}

func TestAnswerRefusesAWait(t *testing.T) {
	for _, wait := range []time.Duration{-1, time.Minute + 1} {
		q := eventlog.Query{Max: 9, Wait: duration.Of(wait)}
		if _, err := numbered(4, 2).Answer(t.Context(), clock.Real(), q); !errors.Is(err, eventlog.ErrWait) {
			t.Errorf("a wait of %s gives %v", wait, err)
		}
	}
}

func TestManyWritersAndReaders(t *testing.T) {
	const writers, calls, size = 8, 50, 3
	l := eventlog.New(writers*calls*size, number)
	var all sync.WaitGroup
	for range writers {
		all.Go(func() {
			for range calls {
				l.Append(make([]event, size)...)
			}
		})
	}
	for range 4 {
		all.Go(func() {
			for seq := uint64(0); seq < writers*calls*size; {
				got := l.Follow(t.Context(), seq, 7)
				for i, e := range got.Events {
					if e.Seq != seq+uint64(i)+1 {
						t.Errorf("after %d the event %d has the number %d", seq, i, e.Seq)
						return
					}
				}
				if n := len(got.Events); !got.Whole || got.Next != seq+uint64(n) || n == 0 {
					t.Errorf("after %d it gives %+v", seq, got)
					return
				}
				seq = got.Next
			}
		})
	}
	all.Wait()
}

func FuzzAfter(f *testing.F) {
	for _, c := range [][4]uint64{{4, 0, 0, 9}, {4, 3, 1, 9}, {4, 11, 2, 2}, {1, 3, 2, 9}, {4, 3, 4, 9}, {4, 11, 1 << 63, 0}} {
		f.Add(uint8(c[0]), uint8(c[1]), c[2], int(c[3]))
	}
	f.Fuzz(func(t *testing.T, keep, got uint8, after uint64, most int) {
		if keep == 0 {
			return
		}
		is := numbered(int(keep), int(got)).After(after, most)
		all, next, whole := is.Events, is.Next, is.Whole
		first, last := uint64(max(0, int(got)-int(keep))), uint64(got)
		if whole != (after >= first && after <= last) {
			t.Errorf("whole is %v", whole)
		}
		if len(all) > max(0, most) || next > last {
			t.Errorf("it gives %d of at most %d, and goes on from %d of %d", len(all), most, next, last)
		}
		for i, e := range all {
			if e.Seq != next-uint64(len(all)-1-i) {
				t.Errorf("event %d of %d has the number %d, and it goes on from %d", i, len(all), e.Seq, next)
			}
		}
		if whole && next-uint64(len(all)) != after || most > 0 && len(all) == 0 && next != last {
			t.Errorf("after %d it gives %d events and goes on from %d", after, len(all), next)
		}
	})
}
