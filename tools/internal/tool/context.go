// SPDX-License-Identifier: BSD-3-Clause

package tool

import (
	"context"
	"io"
)

// step is how much is read or written before it is asked again whether a signal came. The system does not stop within a call.
const step = 4 << 20

// until is a writer that fails once the context has ended.
type until struct {
	ctx context.Context
	w   io.Writer
}

func (u until) Write(b []byte) (n int, err error) {
	for {
		if err := u.ctx.Err(); err != nil {
			return n, err
		}
		k, err := u.w.Write(b[n:min(len(b), n+step)])
		if n += k; err != nil || n == len(b) {
			return n, err
		}
	}
}
