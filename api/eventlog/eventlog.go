// SPDX-License-Identifier: BSD-3-Clause

// Package eventlog keeps the newest events of a program, for clients that read them in pieces. Each event has a number. A client
// says up to which number it has read, and gets the events after that. A client that was away for too long is told that it has
// missed some, and then has to read the state of the program anew.
//
// The numbers count up for as long as the program runs, and begin at 1 again when it is started again. So each log has a name,
// its run, which every answer has too. A client that sees another run than before also has to read the state anew.
//
// If a program goes back to an earlier state of its own, keep the log and append an event that says so. With numbers that go
// back, clients would miss events.
//
// To serve a log over HTTP, take a Query as the input and give the Changes of Answer.
package eventlog

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/duration"
	"github.com/sineferro/libhootl/net/httpserver"
)

// Log keeps events of the type E, which have the numbers 1, 2, 3 and so on. Several goroutines may use it at once.
type Log[E any] struct {
	number func(e *E, seq uint64)
	run    string

	mu   sync.Mutex
	keep uint64
	kept []E // number n is at (n-1) % keep, so that a full log moves nothing
	last uint64
	more chan struct{} // closed and replaced as events come
}

// Changes is the answer to a reader. Its JSON is the same in each API.
type Changes[E any] struct {
	Run    string `json:"run" doc:"The run of the numbers. Where it is another than before, read all anew."`
	Events []E    `json:"changes" doc:"The events, in the order of their numbers."`
	Next   uint64 `json:"seq" doc:"The number to go on from, as the next 'after'."`
	Whole  bool   `json:"whole" doc:"Whether none after 'after' was dropped, and it is not past the last."`
}

const (
	maxWait = time.Minute
	usual   = 1000 // the default of Query.Max too
)

var (
	// ErrWait is for a client that asks Answer to wait for less than no time, or for more than a minute.
	ErrWait = errors.New("eventlog: the wait is not from 0s to 1m")
	// ErrBusy is for a client that would have to wait while too many others do. Answer it with an error, such as 503 Service
	// Unavailable: after an empty success it would ask again at once.
	ErrBusy = errors.New("eventlog: too many clients wait")
)

// Query is what a client of an API asks for. The zero value asks for the oldest 1000 events that the log keeps, without waiting.
// The tags are those of huma, which also checks the limits of Max.
type Query struct {
	After uint64            `query:"after" doc:"The number of the last event that was read. Without it, 0."`
	Max   int               `query:"max" default:"1000" doc:"How many to give at most." minimum:"1" maximum:"10000"`
	Wait  duration.Duration `query:"wait" doc:"How long to wait for one if there is none: '1m' at most."`
}

// New makes an empty log with a new run. It keeps the newest keep events, and panics if keep is less than 1. number writes the
// number of an event into the event. It must not use the log.
func New[E any](keep int, number func(e *E, seq uint64)) *Log[E] {
	if keep < 1 {
		panic("eventlog: a log keeps at least one event")
	}
	return &Log[E]{number: number, run: rand.Text(), keep: uint64(keep), more: make(chan struct{})}
}

// Run returns the name of this log, which no other log has.
func (l *Log[E]) Run() string { return l.run }

// Append adds events in their order, and returns the number of the newest event.
func (l *Log[E]) Append(events ...E) (last uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(events) == 0 {
		return l.last // and nobody is woken
	}
	for _, e := range events {
		l.number(&e, l.last+1)
		if l.last < l.keep {
			l.kept = append(l.kept, e)
		} else {
			l.kept[l.last%l.keep] = e
		}
		l.last++
	}
	close(l.more)
	l.more = make(chan struct{})
	return l.last
}

// Last returns the number of the newest event, or 0 if there was none.
func (l *Log[E]) Last() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

// After returns the events after the number seq, but not more than most. Events is never nil. To go on, pass Next as the next
// seq.
//
// Whole is false in two cases. If the log no longer keeps some events after seq, the answer begins with the oldest event that it
// keeps. If seq is past the last event, as a number of another run may be, the answer has no events.
func (l *Log[E]) After(seq uint64, most int) Changes[E] {
	c, _ := l.after(seq, most)
	return c
}

// Follow is like After, but if there is no event after seq, it waits until one comes or ctx ends. It does not wait if Whole is
// false. If most is less than 1, no event can be given, so it waits until ctx ends even if there are events.
func (l *Log[E]) Follow(ctx context.Context, seq uint64, most int) Changes[E] {
	for {
		c, more := l.after(seq, most)
		if len(c.Events) > 0 || !c.Whole {
			return c
		}
		select {
		case <-more:
		case <-ctx.Done():
			return c
		}
	}
}

// Answer answers the query of a client. If the client wants to wait, Answer waits by clk, and no longer than ctx lasts. A nil clk
// is the real clock.
//
// In a handler of an httpserver, ctx has to be the context of the request, or one made from it. The clients that wait can then
// take only half of the server's places, as httpserver.MayWait says, and one more gets ErrBusy. The only other error is ErrWait.
func (l *Log[E]) Answer(ctx context.Context, clk clock.Clock, q Query) (Changes[E], error) {
	if q.Wait.Duration < 0 || q.Wait.Duration > maxWait {
		return Changes[E]{}, ErrWait
	}
	if clk == nil {
		clk = clock.Real()
	}
	if q.Max < 1 {
		q.Max = usual
	}
	if c := l.After(q.After, q.Max); q.Wait.Duration == 0 || len(c.Events) > 0 || !c.Whole {
		return c, nil
	}
	done, ok := httpserver.MayWait(ctx)
	if !ok {
		return Changes[E]{}, ErrBusy
	}
	defer done()
	ctx, cancel := clock.WithTimeout(ctx, clk, q.Wait.Duration)
	defer cancel()
	return l.Follow(ctx, q.After, q.Max), nil
}

// after gives also what is closed once there are more than it saw.
func (l *Log[E]) after(seq uint64, most int) (Changes[E], <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	dropped := l.last - uint64(len(l.kept))
	c := Changes[E]{l.run, []E{}, min(max(seq, dropped), l.last), seq >= dropped && seq <= l.last}
	for ; c.Next < l.last && len(c.Events) < most; c.Next++ {
		c.Events = append(c.Events, l.kept[c.Next%l.keep])
	}
	return c, l.more
}
