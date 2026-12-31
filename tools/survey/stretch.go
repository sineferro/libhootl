// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"math"
)

func same(b []byte) bool { return bytes.Equal(b[1:], b[:len(b)-1]) }

// The kinds of a stretch.
const (
	erased = "erased" // 0xff, as flash memory is before it is written
	zero   = "zero"
	filled = "filled" // with another byte
	text   = "text"
	data   = "data"  // code too
	dense  = "dense" // compressed or encrypted, or random
)

// denseFrom is the entropy from which a block is dense. Code has about 6 to 7, and what is compressed nearly 8.
const denseFrom = 7.5

// stretch is a part of the area that is alike.
type stretch struct {
	At      int64   `json:"at"`
	Size    int64   `json:"size"`
	Kind    string  `json:"kind"`
	Fill    *byte   `json:"fill,omitempty"` // the byte that all of it is
	Entropy float64 `json:"entropy"`        // in bits for each byte, from 0 to 8, as the mean of the blocks
}

func (s *stretch) end() int64 { return s.At + s.Size }

// blocks cuts the area into blocks, and joins those that are alike.
type blocks struct {
	size int
	all  []stretch
	tail int64 // how many equal bytes the last block ends with
	ends byte  // which byte these are
}

// add takes the next chunk. Each but the last is a multiple of the size of a block.
func (k *blocks) add(b []byte) {
	for ; len(b) > 0; b = b[min(len(b), k.size):] {
		k.block(b[:min(len(b), k.size)])
	}
}

func (k *blocks) block(b []byte) {
	s := stretch{Size: int64(len(b))}
	var before *stretch
	if n := len(k.all); n > 0 {
		before = &k.all[n-1]
		s.At = before.end()
	}
	first, tail, ends := equal(b, 0, 1), k.tail, k.ends
	k.tail, k.ends = equal(b, len(b)-1, -1), b[len(b)-1]
	if first == s.Size {
		s.Fill, s.Kind = new(b[0]), kindOf(b[0])
	} else {
		own := b // what is empty at its ends says nothing of the rest
		if kindOf(b[0]) != filled {
			own = own[first:]
		}
		if kindOf(k.ends) != filled {
			own = own[:int64(len(own))-k.tail]
		}
		s.Entropy, s.Kind = judge(own)
	}
	switch {
	case before == nil:
	case before.Kind == s.Kind && (s.Fill == nil || *s.Fill == *before.Fill):
		size := float64(before.Size + s.Size)
		before.Entropy = (before.Entropy*float64(before.Size) + s.Entropy*float64(s.Size)) / size
		before.Size += s.Size
		return
	// Equal bytes beside a stretch of them belong to it, so that its ends are exact.
	case s.Fill != nil && before.Fill == nil && ends == *s.Fill:
		s.At, s.Size = s.At-tail, s.Size+tail
		if before.Size -= tail; before.Size == 0 { // it was one block, of the bytes before it and of these
			k.all = k.all[:len(k.all)-1]
		}
	case s.Fill == nil && before.Fill != nil && b[0] == *before.Fill:
		before.Size += first
		s.At, s.Size = s.At+first, s.Size-first
	}
	k.all = append(k.all, s)
}

// equal counts the bytes from i on that are as the first of them.
func equal(b []byte, i, step int) (n int64) {
	if same(b) {
		return int64(len(b))
	}
	for c := b[i]; i >= 0 && i < len(b) && b[i] == c; i += step {
		n++
	}
	return n
}

func kindOf(fill byte) string {
	switch fill {
	case 0:
		return zero
	case 0xff:
		return erased
	default:
		return filled
	}
}

// joined returns fewer stretches: a few blocks of another density between two that are alike tell nothing.
func (k *blocks) joined() []stretch {
	var all []stretch
	for i, s := range k.all {
		if n := len(all); n > 0 && s.Fill == nil && all[n-1].Fill == nil && (s.Kind == all[n-1].Kind ||
			s.Size <= 4*int64(k.size) && i+1 < len(k.all) && k.all[i+1].Kind == all[n-1].Kind) {
			before := &all[n-1]
			size := float64(before.Size + s.Size)
			before.Entropy = (before.Entropy*float64(before.Size) + s.Entropy*float64(s.Size)) / size
			before.Size += s.Size
			continue
		}
		all = append(all, s)
	}
	return all
}

func judge(b []byte) (entropy float64, kind string) {
	var count [256]int
	for _, c := range b {
		count[c]++
	}
	n, readable := len(b), 0
	for c, times := range count {
		if times == 0 {
			continue
		}
		p := float64(times) / float64(n)
		entropy -= p * math.Log2(p)
		if c >= ' ' && c <= '~' || c == '\n' || c == '\t' || c == '\r' {
			readable += times
		}
	}
	switch {
	case n > 0 && readable >= n-n/50: // a few bytes may be something else
		return entropy, text
	case entropy >= denseFrom:
		return entropy, dense
	default:
		return entropy, data
	}
}
