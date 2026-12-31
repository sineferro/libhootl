// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

const (
	flash = "0123456789abcdef"
	// These are what sha256sum prints.
	ofAll  = "9f9f5111f7b27a781f1f1ddde5ebc2dd2b796bfc7365c9c28b548e564176929f" // of flash
	ofABCD = "88d4266fd4e6338d13b845fcf289579d209c897823b9217da3e161936f031589"
)

func TestSum(t *testing.T) {
	in := tooltest.File(t, []byte(flash))
	if got := tooltest.OK(t, root(), "sum", "--in", in); got != ofAll+"\n" {
		t.Errorf("all has %s", got)
	}
	want := "{\n  \"at\": 10,\n  \"size\": 4,\n  \"sha256\": \"" + ofABCD + "\"\n}\n"
	if got := tooltest.OK(t, root(), "sum", "--json", "--in", in, "--at", "0xa", "--size", "4"); got != want {
		t.Errorf("a part has %s, want %s", got, want)
	}
	tooltest.Fails(t, 1, root(), "sum", "--in", in, "--at", "10", "--size", "7")
	tooltest.Fails(t, 1, root(), "sum", "--in", in, "--at", "16") // nothing is there
}

func TestCut(t *testing.T) {
	in := tooltest.File(t, []byte(flash))
	tooltest.OK(t, root(), "cut", "--in", in, "--at", "10", "--size", "4", "--out", in+".cut")
	if got := tooltest.Read(t, in+".cut"); string(got) != "abcd" {
		t.Errorf("it cut %q", got)
	}
	tooltest.Fails(t, 1, root(), "cut", "--in", in, "--at", "10", "--size", "7", "--out", in+".more")
	tooltest.Fails(t, 1, root(), "cut", "--in", in, "--at", "16", "--out", in+".more")
	tooltest.NotThere(t, in+".more")
}

func TestPut(t *testing.T) {
	piece := tooltest.File(t, []byte("WXYZ"))
	for _, c := range []struct {
		name string
		code exitcode.Code
		args string
		want string // the image afterwards
	}{
		{"no guard", 0, "--at 10", "0123456789WXYZef"},
		{"at the very end", 0, "--at 12", "0123456789abWXYZ"},
		{"the hash is right", 0, "--at 10 --expect-sha256 " + ofABCD, "0123456789WXYZef"},
		{"the hash of a larger region", 0, "--at 0 --size 16 --expect-sha256 " + ofAll, "WXYZ456789abcdef"},
		{"the bytes are right", 0, "--at 10 --expect-bytes 6162", "0123456789WXYZef"},
		{"past the end", 1, "--at 13", ""},
		{"another hash", 1, "--at 9 --expect-sha256 " + ofABCD, ""},
		{"other bytes", 1, "--at 10 --expect-bytes 6163", ""},
		{"one guard of two is right", 1, "--at 10 --expect-bytes 6163 --expect-sha256 " + ofABCD, ""},
		{"longer than the region", 1, "--at 0 --size 3", ""},
		{"a region past the end", 1, "--at 10 --size 7", ""},
		{"half a hash", 2, "--at 10 --expect-sha256 " + ofABCD[:32], ""},
		{"no hex", 2, "--at 10 --expect-bytes 6", ""},
		{"more bytes than the region", 2, "--at 10 --expect-bytes 6162636465", ""},
		{"an empty guard", 2, "--at 10 --expect-sha256 ", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := tooltest.File(t, []byte(flash))
			args := append([]string{"put", piece, "--in", in, "--in-place"}, strings.Split(c.args, " ")...)
			want := c.want
			if c.code == 0 {
				tooltest.OK(t, root(), args...)
			} else {
				want = flash
				tooltest.Fails(t, c.code, root(), args...)
			}
			if got := tooltest.Read(t, in); !bytes.Equal(got, []byte(want)) {
				t.Errorf("the image is %q, want %q", got, want)
			}
		})
	}
	in := tooltest.File(t, []byte(flash))
	tooltest.Fails(t, 2, root(), "put", tooltest.File(t, nil), "--in", in, "--in-place")
	tooltest.Fails(t, 2, root(), "put", piece, "--in", in)
}

func TestBuild(t *testing.T) {
	a, b := tooltest.File(t, []byte("abcd")), tooltest.File(t, []byte("xy"))
	for _, c := range []struct {
		name string
		code exitcode.Code
		args []string
		want string
	}{
		{"none", 0, []string{"--size", "4"}, "\xff\xff\xff\xff"},
		{"with a gap, in any order", 0, []string{"--size", "0xa", "8=" + b, "0x2=" + a}, "\xff\xffabcd\xff\xffxy"},
		{"side by side, filled with another byte", 0, []string{"--size", "7", "--fill", "0", "0=" + a, "4=" + b}, "abcdxy\x00"},
		{"larger than what is written at once", 0, []string{"--size", "0x20001", "0x20000=" + tooltest.File(t, []byte("z"))},
			strings.Repeat("\xff", 0x20000) + "z"},
		{"one over the other", 1, []string{"--size", "10", "0=" + a, "3=" + b}, ""},
		{"past the end", 1, []string{"--size", "10", "7=" + a}, ""},
		{"behind the end", 1, []string{"--size", "10", "11=" + a}, ""},
		{"no size", 2, []string{"--size", "0"}, ""},
		{"no byte", 2, []string{"--size", "4", "--fill", "256"}, ""},
		{"no place", 2, []string{"--size", "4", a}, ""},
		{"no such file", 2, []string{"--size", "4", "0=" + a + ".none"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := a + c.name
			args := append([]string{"build", "--out", out}, c.args...)
			if c.code != 0 {
				tooltest.Fails(t, c.code, root(), args...)
				tooltest.NotThere(t, out)
				return
			}
			tooltest.OK(t, root(), args...)
			if got := tooltest.Read(t, out); string(got) != c.want {
				t.Errorf("it made %d bytes, want %d", len(got), len(c.want))
			}
		})
	}
}

func TestInterrupted(t *testing.T) {
	in := tooltest.File(t, []byte(flash))
	piece := tooltest.File(t, []byte("WXYZ"))
	tooltest.Interrupted(t, root, filepath.Dir(in), "sum", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "cut", "--in", in, "--out", in+".cut")
	tooltest.Interrupted(t, root, filepath.Dir(in), "build", "--size", "20", "--out", in+".new", "4="+piece)
	tooltest.Interrupted(t, root, filepath.Dir(in), "put", piece, "--in", in, "--in-place", "--backup", in+".old")
}
