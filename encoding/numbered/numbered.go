// SPDX-License-Identifier: BSD-3-Clause

// Package numbered reads the one way in which a file written by hand names many alike: a text with a range of whole numbers in
// it, as gpu{1..8} or row-{1,3..5}.
//
// A caller that needs the numbers too gives Expand the braces alone, and one whose texts may have several ranges gives it one
// after the other.
package numbered

import (
	"errors"
	"strconv"
	"strings"
)

// Why a text is refused. None quotes the text, whose place its reader knows.
var (
	ErrRange  = errors.New("does not hold one range in braces")
	ErrNumber = errors.New("has a range of something that is neither a number, unpadded, nor two in order, as 1..18")
	ErrMany   = errors.New("stands for more than are allowed")
)

// Ranged says whether text has a brace, so that Expand and nothing else can read it.
func Ranged(text string) bool { return strings.ContainsAny(text, "{}") }

// Expand is the texts that one with a range stands for, in the order of the range, which are most at most.
func Expand(text string, most int) ([]string, error) {
	before, rest, _ := strings.Cut(text, "{")
	body, after, ok := strings.Cut(rest, "}")
	if !ok || Ranged(before+body+after) {
		return nil, ErrRange
	}
	var all []string
	for part := range strings.SplitSeq(body, ",") {
		first, last, ok := strings.Cut(part, "..")
		if !ok {
			last = first
		}
		lo, okLo := Number(first)
		hi, okHi := Number(last)
		if !okLo || !okHi || lo > hi {
			return nil, ErrNumber
		}
		if hi-lo >= most-len(all) {
			return nil, ErrMany
		}
		for n := lo; n <= hi; n++ {
			all = append(all, before+strconv.Itoa(n)+after)
		}
	}
	return all, nil
}

// Number reads a number written in the one way that a text made from it has.
func Number(text string) (int, bool) {
	n, err := strconv.Atoi(text)
	return n, err == nil && n >= 0 && strconv.Itoa(n) == text
}
