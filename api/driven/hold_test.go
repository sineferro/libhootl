// SPDX-License-Identifier: BSD-3-Clause

package driven

import (
	"errors"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
)

func TestHolds(t *testing.T) {
	base := clock.NewDriven(epoch)
	c := NewClock(base)
	set(t, c, Line{Number: 1, Epoch: epoch, Site: site, Scale: 2})
	h := NewHolds("run", base, c, 30*time.Second)
	held := 0
	take := func() (Hold, error) {
		return h.Take(func() (func(), error) { held++; return func() { held-- }, nil })
	}
	while := func(id string) error { return h.While(id, func() error { return nil }) }
	expect := func(what string, is, want error, holds int) {
		t.Helper()
		if is != want || held != holds { //nolint:errorlint // as it is
			t.Errorf("%s: %v with %d held, want %v with %d", what, is, held, want, holds)
		}
	}
	expect("nothing is held", while(""), ErrNotHeld, 0)
	expect("a release of nothing", h.Release(""), ErrNotHeld, 0)
	first, err := take()
	expect("a hold", err, nil, 1)
	if first.ID != "run-1" || !first.Until.Equal(at(60)) || first.Lasts.Duration != 30*time.Second {
		t.Errorf("the hold is %+v", first)
	}
	_, err = take()
	expect("a second", err, ErrHeld, 1)
	expect("under it", while(first.ID), nil, 1)
	expect("under any", while(""), nil, 1)
	expect("under another", while("run-2"), ErrNotHeld, 1)
	expect("the release of another", h.Release("run-2"), ErrNotHeld, 1)
	expect("its release", h.Release(first.ID), nil, 0)
	expect("its release again", h.Release(first.ID), ErrNotHeld, 0)

	base.Advance(20 * time.Second)
	second, err := take()
	expect("another hold", err, nil, 1)
	base.Advance(30*time.Second - 1) // the limit of the first one passes
	expect("before its end", while(second.ID), nil, 1)
	base.Advance(1)
	expect("after it", while(second.ID), ErrNotHeld, 0)
	if second.ID == first.ID {
		t.Error("two holds have one ID")
	}

	no := errors.New("no")
	_, err = h.Take(func() (func(), error) { return nil, no })
	expect("one that fails", err, no, 0)
	expect("after it", while(""), ErrNotHeld, 0)
	if _, err = take(); err != nil {
		t.Error(err)
	}
	expect("what fails under a hold", h.While("", func() error { return no }), no, 1)
	h.End()
	h.End()
	expect("after the end", while(""), ErrNotHeld, 0)
}
