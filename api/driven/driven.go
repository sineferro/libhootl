// SPDX-License-Identifier: BSD-3-Clause

// Package driven is for a simulator that another program drives, its parent: that alone says what is done to it, and how its
// time goes. It has the rules that both keep, so that a message that was lost, came twice or came late does no harm.
//
//   - What the parent sends has a number, which Steps looks at. So a parent that got no answer sends the same again.
//   - The parent is missed once it was not heard for a while, by Parent. The run of the simulator is then not valid, for the
//     reason NoParent, as what it was told last may no longer be so.
//   - The time goes by a Line of the parent's, by Clock. Several simulators with the same line have the same time, and no message
//     is needed for that while it goes.
//   - Several simulators are saved at one instant under a Hold of each, which Holds gives. Each has an ID, so that whoever took
//     it learns when it is over.
//
// The numbers are those of one run of the simulator. A parent that gets a WrongNumber has missed something: it goes on with the
// number that is expected, and says all anew. That is so if the simulator was started again, and also if the parent was.
//
// A simulator that nobody drives is free. It refuses what only a parent may send with the word Free, and one that is driven
// refuses with the word Driven what only a free one takes.
package driven

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// The words that an API has for these rules.
const (
	Free      = "free"        // a mode, and the reason of a refusal
	Driven    = "driven"      // the same
	OutOfStep = "out-of-step" // the reason of the refusal for a WrongNumber
	NoParent  = "no-parent"   // why a run is not valid, and the kind of the event by which that begins and ends
)

// WrongNumber is the error for a number that is neither the last again, with the same body, nor one that may follow.
type WrongNumber struct{ Expected uint64 }

func (w WrongNumber) Error() string {
	return fmt.Sprintf("driven: the number %d is expected", w.Expected)
}

// Steps does what a parent sends, each thing once. A is what it answers. The zero value expects the number 1. Steps has no lock:
// guard it with the one under which the steps are done, so that a repeat waits for the first to end.
type Steps[A any] struct {
	last   atomic.Uint64
	body   [sha256.Size]byte
	answer A
}

// Do calls do if number is the next one, and keeps its answer. For the last number with the same body it returns that answer
// again, and do is not called. Any other number is a WrongNumber.
//
// If do fails, Do returns its error and the number stays free, so do must have changed nothing then. body is what was sent,
// with the types of the API. It is compared as JSON.
func (s *Steps[A]) Do(number uint64, body any, do func() (A, error)) (answer A, err error) {
	last := s.last.Load()
	if !s.Fits(number) {
		return answer, WrongNumber{last + 1}
	}
	sum := sha256.New()
	if err := json.MarshalWrite(sum, body, json.Deterministic(true)); err != nil {
		return answer, fmt.Errorf("driven: the body of a step: %w", err)
	}
	is := [sha256.Size]byte(sum.Sum(nil))
	if number == last {
		if is != s.body {
			return answer, WrongNumber{last + 1}
		}
		return s.answer, nil
	}
	made, err := do()
	if err != nil {
		return answer, err
	}
	s.body, s.answer = is, made
	s.last.Store(number)
	return made, nil
}

// Last returns the number of the last step that was done, 0 for none.
func (s *Steps[A]) Last() uint64 { return s.last.Load() }

// Fits returns whether a step with this number would be done now, or is the last one again. It needs no lock.
func (s *Steps[A]) Fits(number uint64) bool {
	last := s.last.Load()
	return number > 0 && (number == last || number == last+1)
}

// Parent knows when the parent was last heard. It is safe for concurrent use.
type Parent struct {
	clk     clock.Clock
	silence time.Duration

	mu    sync.Mutex
	heard time.Time
	calls int           // that are under way
	back  chan struct{} // is closed at the next sign of the parent, nil if nobody waits for one
}

// NewParent returns a Parent that is heard now, and is silent once nothing was heard for the time silence. With 0 it never is.
// clk is the real clock in a program, as a parent does not live by the time of what it drives.
func NewParent(clk clock.Clock, silence time.Duration) *Parent {
	return &Parent{clk: clk, silence: silence, heard: clk.Now()}
}

// Hear is for each message of the parent as it arrives. Do not call it for one with a wrong number: that parent knows of another
// run, and the simulator goes by what it was told before.
func (p *Parent) Hear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hear()
}

// hear requires p.mu.
func (p *Parent) hear() {
	p.heard = p.clk.Now()
	if p.back != nil {
		close(p.back)
		p.back = nil
	}
}

// Call is Hear for a message that may take long to do. The parent waits for the answer, so it is not missed until over is called,
// which is the last sign of it.
func (p *Parent) Call() (over func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.hear()
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.calls--
		p.hear()
	}
}

// Silent returns whether the parent is missed.
func (p *Parent) Silent() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.silent()
}

// silent requires p.mu.
func (p *Parent) silent() bool {
	return p.silence > 0 && p.calls == 0 && p.clk.Now().Sub(p.heard) >= p.silence
}

// Follow calls tell each time that the parent is missed, and each time that it is back, until ctx ends. A parent that is back at
// once may be passed over.
func (p *Parent) Follow(ctx context.Context, tell func(silent bool)) {
	for was := false; ; {
		p.mu.Lock()
		is, left := p.silent(), p.silence
		if is && p.back == nil {
			p.back = make(chan struct{})
		}
		back := p.back
		if p.calls == 0 {
			left -= p.clk.Now().Sub(p.heard)
		}
		p.mu.Unlock()
		if is != was {
			was = is
			tell(is)
		}
		if is {
			select {
			case <-back:
				continue
			case <-ctx.Done():
				return
			}
		}
		if p.silence <= 0 {
			<-ctx.Done()
			return
		}
		due := p.clk.NewTimer(left)
		select {
		case <-due.C():
		case <-ctx.Done():
			due.Stop()
			return
		}
	}
}
