// SPDX-License-Identifier: BSD-3-Clause

package tap

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

// A tap of another user takes a second user ID, which an unprivileged test cannot have, so the kernel's answer is given.
func TestRefused(t *testing.T) {
	for _, c := range []struct {
		err  unix.Errno
		is   error
		want string
	}{
		{unix.EBUSY, ErrBusy, "another process has the tap sw1: stop it, or give another tap"},
		{unix.EPERM, ErrOther, "the tap sw1 is not this user's"},
		{unix.EINVAL, ErrOther, "sw1 is no tap of one queue: invalid argument"},
	} {
		err := refused("sw1", c.err)
		if !errors.Is(err, c.is) || !errors.Is(err, c.err) || err.Error() != c.want {
			t.Errorf("%v: %v", c.err, err)
		}
	}
}
