// SPDX-License-Identifier: BSD-3-Clause

//go:build !linux

package tap_test

import (
	"errors"
	"testing"

	"github.com/sineferro/libhootl/net/tap"
)

func TestNoTaps(t *testing.T) {
	if f, err := tap.Open("tap0"); f != nil || !errors.Is(err, tap.ErrNoTaps) {
		t.Errorf("Open = %v, %v", f, err)
	}
	if err := tap.Check("tap0"); !errors.Is(err, tap.ErrNoTaps) {
		t.Errorf("Check = %v", err)
	}
}
