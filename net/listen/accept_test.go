// SPDX-License-Identifier: BSD-3-Clause

package listen_test

import (
	"context"
	"errors"
	"slices"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/net/listen"
)

func TestAccept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var errs []error
		accept := func() (string, error) {
			if len(errs) == 0 {
				return "a client", nil
			}
			err := errs[0]
			errs = errs[1:]
			return "", err
		}
		var waits []time.Duration
		say := func(_ error, wait time.Duration) { waits = append(waits, wait) }

		errs = []error{syscall.EMFILE, syscall.ENFILE, syscall.ENOBUFS, syscall.ENOMEM}
		begun := time.Now()
		if c, err := listen.Accept(t.Context(), accept, say); c != "a client" || err != nil {
			t.Errorf("after four shortages it gives %q, %v", c, err)
		}
		const ms = time.Millisecond
		if took := time.Since(begun); took != 75*ms || !slices.Equal(waits, []time.Duration{5 * ms, 10 * ms, 20 * ms, 40 * ms}) {
			t.Errorf("it took %s, in waits of %v", took, waits)
		}

		errs, begun = slices.Repeat([]error{syscall.EMFILE}, 60), time.Now()
		if _, err := listen.Accept(t.Context(), accept, nil); err != nil || time.Since(begun) > time.Minute {
			t.Errorf("60 shortages took %s, %v", time.Since(begun), err)
		}

		errs = []error{syscall.EMFILE, syscall.EINVAL, nil}
		if _, err := listen.Accept(t.Context(), accept, nil); !errors.Is(err, syscall.EINVAL) {
			t.Errorf("another error gives %v", err)
		}

		ctx, end := context.WithCancel(t.Context())
		time.AfterFunc(time.Millisecond, end)
		errs, begun = slices.Repeat([]error{syscall.EMFILE}, 60), time.Now()
		_, err := listen.Accept(ctx, accept, nil)
		if !errors.Is(err, syscall.EMFILE) || time.Since(begun) != time.Millisecond {
			t.Errorf("after the end it goes on for %s, %v", time.Since(begun), err)
		}
	})
}
