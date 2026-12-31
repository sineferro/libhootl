// SPDX-License-Identifier: BSD-3-Clause

package scan

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"testing"
)

func TestLook(t *testing.T) {
	b := []byte("abcabcab-aaa---abcab")
	for _, chunk := range []int{1, 2, 3, 7, 8, 19, 20, 0} {
		a := &Area{R: bytes.NewReader(b), Size: int64(len(b)), Chunk: chunk}
		var first, second []int64
		var all []byte
		err := a.Look([]Pattern{{[]byte("abcab"), func(at int64) { first = append(first, at) }},
			{[]byte("aa"), func(at int64) {
				second = append(second, at)
				if got := a.Bytes(at-1, 3); len(got) != 3 || string(got[1:]) != "aa" {
					t.Errorf("around %d is %q", at, got)
				}
			}}}, func(b []byte) { all = append(all, b...) })
		if err != nil || !slices.Equal(first, []int64{0, 3, 15}) || !slices.Equal(second, []int64{9, 10}) ||
			!bytes.Equal(all, b) {
			t.Errorf("in chunks of %d it finds %v and %v in %q, %v", chunk, first, second, all, err)
		}
	}
}

func TestLookEmpty(t *testing.T) {
	n := 0
	hit := func(int64) { n++ }
	a := &Area{R: bytes.NewReader(make([]byte, 100)), Size: 100, Chunk: 16}
	if err := a.Look([]Pattern{{[]byte{0, 0}, hit}, {[]byte{0, 1}, hit}}, nil); err != nil || n != 99 {
		t.Errorf("it finds %d, %v", n, err)
	}
}

func TestShorter(t *testing.T) {
	a := &Area{R: bytes.NewReader(make([]byte, 100)), Size: 101}
	if err := a.Look(nil, nil); err == nil || errors.Is(err, io.EOF) {
		t.Errorf("a file that became shorter gives %v", err)
	}
	if b := a.Bytes(99, 2); b != nil {
		t.Errorf("it reads %v", b)
	}
}

func TestBytes(t *testing.T) {
	a := &Area{R: bytes.NewReader([]byte("abc")), Size: 3}
	for _, c := range []struct {
		at, n int64
		want  []byte
	}{{0, 3, []byte("abc")}, {3, 0, []byte{}}, {2, 2, nil}, {-1, 1, nil}, {4, 0, nil}, {1 << 62, 1 << 62, nil}, {0, -1, nil}} {
		if got := a.Bytes(c.at, c.n); !bytes.Equal(got, c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("%d bytes at %d are %q, want %q", c.n, c.at, got, c.want)
		}
	}
}
