// SPDX-License-Identifier: BSD-3-Clause

package crash

import "strings"

// OfGo says that the frame is of Go itself: of a builtin, the runtime or the standard library. A module is taken to have a dot
// in the first element of its path, as one that can be fetched has.
func (f Frame) OfGo() bool {
	first, _, _ := strings.Cut(f.Package, "/")
	return first != "main" && !strings.Contains(first, ".")
}

// Culprit returns the frame by which a crash is told apart from others: the innermost that is not of Go itself, or the
// outermost if all are. It returns false for no frames.
func Culprit(frames []Frame) (Frame, bool) {
	for _, f := range frames {
		if !f.OfGo() {
			return f, true
		}
	}
	if len(frames) == 0 {
		return Frame{}, false
	}
	return frames[len(frames)-1], true
}
