// SPDX-License-Identifier: BSD-3-Clause

package child_test

import (
	"bytes"
	"testing"

	"github.com/sineferro/libhootl/qemu/child"
)

func TestTail(t *testing.T) {
	const most = 64 << 10
	if got := child.NewTail(most).Text(); len(got) != 0 {
		t.Errorf("a tail with no writes holds %d bytes", len(got))
	}
	for _, c := range []struct {
		name   string
		writes []int
	}{
		{"a write of nothing", []int{0}},
		{"writes that do not fill it", []int{10, 20}},
		{"one that fills it exactly", []int{most}},
		{"one larger than it", []int{3 * most}},
		{"the first one just larger than it", []int{most + 5}},
		{"one that spans the boundary of filling", []int{most - 10, 30}},
		{"one that wraps after a fill", []int{most, 7, 40 << 10, 40 << 10}},
		{"a large one after a part fill", []int{100, 2 * most, 7}},
		{"a large one after a wrap, then a small", []int{most + 9, 3, 2 * most, 3, 11}},
		{"a fill, a fill and a byte", []int{most, most, 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tail := child.NewTail(most)
			var all []byte
			for _, n := range c.writes {
				b := make([]byte, n)
				for i := range b {
					b[i] = byte((len(all) + i) % 251) // a period no size of it divides, so a rotation shows
				}
				if got, err := tail.Write(b); got != n || err != nil {
					t.Fatalf("Write of %d = %d, %v", n, got, err)
				}
				all = append(all, b...)
				if want := all[max(0, len(all)-most):]; !bytes.Equal(tail.Text(), want) {
					t.Fatalf("after %d bytes the tail is not the newest %d", len(all), len(want))
				}
			}
		})
	}
	t.Run("the text is a copy", func(t *testing.T) {
		tail := child.NewTail(4)
		_, _ = tail.Write([]byte("abcd"))
		got := tail.Text()
		_, _ = tail.Write([]byte("ef"))
		if string(got) != "abcd" || string(tail.Text()) != "cdef" {
			t.Errorf("got %q and then %q", got, tail.Text())
		}
	})
}
