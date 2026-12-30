// SPDX-License-Identifier: BSD-3-Clause

package i2c

import "sync/atomic"

// silence is embedded in every part of this package.
type silence struct{ on atomic.Bool }

// SetSilent makes the part stop answering, as one that is not there or has no power, or answer again. A part answers from the
// start. It keeps what it holds while it is silent, and can be given new values.
func (s *silence) SetSilent(silent bool) { s.on.Store(silent) }
