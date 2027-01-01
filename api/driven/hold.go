// SPDX-License-Identifier: BSD-3-Clause

package driven

import (
	"cmp"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/duration"
)

// The words that an API has for the refusals of Holds.
const (
	Held    = "held"     // for ErrHeld
	NotHeld = "not-held" // for ErrNotHeld
)

// Why Holds refuses something.
var (
	ErrHeld    = errors.New("driven: there is a hold already")
	ErrNotHeld = errors.New("driven: there is no hold with this id, or not any more")
)

// Hold is the answer to a caller that has a simulator hold still, so that snapshots of several are of one instant. Whoever gives
// its ID with a snapshot and with the release knows by the answers that nothing moved in between.
type Hold struct {
	ID    string            `json:"id" doc:"Names this hold to the snapshot and the release."`
	Until time.Time         `json:"until" doc:"When it ends by itself, by the simulated time as that goes now."`
	Lasts duration.Duration `json:"lasts" doc:"How long that is by the computer's time, which never stands."`
}

// Time is the simulated time, and how fast it goes. Clock and clock.Scaled have both.
type Time interface {
	Now() time.Time
	Scale() float64
}

// Holds has one hold at a time, which ends with its release or after a while, as who took it may be gone. It is safe for
// concurrent use.
type Holds struct {
	run   string
	base  clock.Clock
	time  Time
	lasts time.Duration

	taking sync.Mutex // one Take at a time
	mu     sync.Mutex // also held while a While goes on
	count  uint64
	id     string // "" for no hold
	let    func()
	limit  clock.Timer
}

// NewHolds returns a Holds whose holds last so long by base, the real clock if that is nil. run is another text in each run of
// the program, as eventlog.Log.Run gives it, so that no hold of an earlier run has the ID of one of this.
func NewHolds(run string, base clock.Clock, t Time, lasts time.Duration) *Holds {
	return &Holds{run: run, base: cmp.Or(base, clock.Real()), time: t, lasts: lasts}
}

// Take calls hold, which has the simulator hold still and returns what ends that, or an error and has changed nothing. If there
// is a hold already it is ErrHeld, and that one gets no more time.
func (h *Holds) Take(hold func() (release func(), err error)) (Hold, error) {
	h.taking.Lock()
	defer h.taking.Unlock()
	if h.While("", func() error { return nil }) == nil {
		return Hold{}, ErrHeld
	}
	let, err := hold()
	if err != nil {
		return Hold{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count++
	id := h.run + "-" + strconv.FormatUint(h.count, 10)
	h.id, h.let = id, let
	h.limit = h.base.AfterFunc(h.lasts, func() { h.Release(id) }) //nolint:errcheck // it was released then
	return Hold{ID: id, Until: h.time.Now().Add(time.Duration(float64(h.lasts) * h.time.Scale())).UTC(),
		Lasts: duration.Of(h.lasts)}, nil
}

// Release ends the hold with an ID. ErrNotHeld says that it had ended before, so what was done under it may not be of one
// instant.
func (h *Holds) Release(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if id == "" || id != h.id {
		return ErrNotHeld
	}
	h.release()
	return nil
}

// End releases any hold, for the end of the program.
func (h *Holds) End() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.id != "" {
		h.release()
	}
}

func (h *Holds) release() {
	h.limit.Stop()
	h.id = ""
	h.let()
}

// While calls do under the hold with an ID, or with "" under any, which does not end before do returns. Without that hold it is
// ErrNotHeld, and do is not called. do must not call h.
func (h *Holds) While(id string, do func() error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.id == "" || id != "" && id != h.id {
		return ErrNotHeld
	}
	return do()
}
