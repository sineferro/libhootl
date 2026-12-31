// SPDX-License-Identifier: BSD-3-Clause

package tool

import (
	"errors"
	"io"
	"testing"
)

func TestCaught(t *testing.T) {
	do := func(b []byte) (err error) {
		defer Caught(&err)
		if b[0] == 0 { // it panics if there is none
			return io.EOF
		}
		return nil
	}
	if err := do(nil); !errors.Is(err, ErrPanic) {
		t.Errorf("a panic becomes %v", err)
	}
	if err := do([]byte{0}); !errors.Is(err, io.EOF) {
		t.Errorf("an error becomes %v", err)
	}
	if err := do([]byte{1}); err != nil {
		t.Errorf("nothing becomes %v", err)
	}
}
