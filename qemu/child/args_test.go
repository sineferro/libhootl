// SPDX-License-Identifier: BSD-3-Clause

package child_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/sineferro/libhootl/qemu/child"
)

func TestStreams(t *testing.T) {
	want := []string{
		"-chardev", "socket,id=qmp,fd=3", "-object", "monitor-qmp,id=mon0,chardev=qmp",
		"-chardev", "socket,id=con,fd=4", "-serial", "chardev:con",
	}
	got := child.Streams()
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	// A caller appends to what it is given.
	got[0] = "changed"
	if !slices.Equal(child.Streams(), want) {
		t.Error("the next call has what the caller of the last one wrote")
	}
}

func TestAccelerators(t *testing.T) {
	for _, c := range []struct{ goos, goarch, guest, want string }{
		{"linux", "amd64", "amd64", "kvm:tcg"},
		{"linux", "arm64", "arm64", "kvm:tcg"},
		{"darwin", "amd64", "amd64", "hvf:tcg"},
		{"darwin", "arm64", "arm64", "hvf:tcg"},
		{"freebsd", "amd64", "amd64", "tcg"},
		{"openbsd", "arm64", "arm64", "tcg"},
		{"netbsd", "amd64", "amd64", "tcg"},
		{"linux", "arm64", "amd64", "tcg"},
		{"darwin", "arm64", "amd64", "tcg"},
		{"linux", "amd64", "arm64", "tcg"},
	} {
		t.Run(fmt.Sprintf("%s on %s/%s", c.guest, c.goos, c.goarch), func(t *testing.T) {
			if got := child.Accelerators(c.goos, c.goarch, c.guest); got != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}
