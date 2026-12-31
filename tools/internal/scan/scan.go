// SPDX-License-Identifier: BSD-3-Clause

// Package scan looks for bytes in a part of an image that may be larger than the memory.
package scan

import (
	"bytes"
	"context"
	"errors"
	"io"
)

// Chunk is how much an area reads at once if it does not say so itself.
const Chunk = 1 << 20

// Area is the part of an image that is looked at. It reads what is in the present chunk from memory, as an image can have very
// many places that look like the beginning of something.
type Area struct {
	R     io.ReaderAt
	Size  int64
	Chunk int // 0 is Chunk
	// Context ends what is done with the area. It may be nil.
	Context context.Context

	b  []byte // the present chunk, and what follows it for as long as the longest pattern
	at int64
}

// Err tells whether the context of the area has ended. Who works long on what was read asks for it.
func (a *Area) Err() error {
	if a.Context == nil {
		return nil
	}
	return a.Context.Err()
}

// ReadAt is of io.ReaderAt.
func (a *Area) ReadAt(b []byte, at int64) (int, error) {
	if at >= a.at && at+int64(len(b)) <= a.at+int64(len(a.b)) {
		return copy(b, a.b[at-a.at:]), nil
	}
	return a.R.ReadAt(b, at)
}

// Bytes returns n bytes from at on, or nil if the area does not have them.
func (a *Area) Bytes(at, n int64) []byte {
	if at < 0 || n < 0 || at > a.Size-n {
		return nil
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(io.NewSectionReader(a, at, n), b); err != nil {
		return nil
	}
	return b
}

// Pattern is bytes to look for, at least one, and what to do at each place that has them.
type Pattern struct {
	Is  []byte
	Hit func(at int64)
}

// Look goes through the area once. It calls each, unless that is nil, with every chunk, and Hit for each place of a pattern. The
// places of one pattern come in their order.
func (a *Area) Look(patterns []Pattern, each func([]byte)) error {
	chunk, more := a.Chunk, 0
	if chunk == 0 {
		chunk = Chunk
	}
	for _, p := range patterns {
		more = max(more, len(p.Is)-1)
	}
	all := make([]byte, min(int64(chunk+more), a.Size))
	a.b = nil
	for at := int64(0); at < a.Size; at += int64(chunk) {
		b := all[:min(int64(len(all)), a.Size-at)]
		if n, err := a.R.ReadAt(b, at); n < len(b) {
			if errors.Is(err, io.EOF) {
				err = errors.New("it became shorter while it was read")
			}
			return err
		}
		a.b, a.at = b, at
		own := min(len(b), chunk)
		if each != nil {
			each(b[:own])
		}
		plain := same(b) // most of many an image is empty
		for _, p := range patterns {
			if plain && !same(p.Is) {
				continue
			}
			for i := 0; i < own; i++ {
				next := bytes.Index(b[i:min(len(b), own+len(p.Is)-1)], p.Is)
				if next < 0 {
					break
				}
				i += next
				p.Hit(at + int64(i))
			}
		}
	}
	return nil
}

func same(b []byte) bool { return bytes.Equal(b[1:], b[:len(b)-1]) }
