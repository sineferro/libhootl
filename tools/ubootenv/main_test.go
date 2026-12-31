// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/firmware/ubootenv"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

// flash is an image with 16 bytes before the variables and 16 behind them.
func flash(t *testing.T, region []byte) string {
	t.Helper()
	other := bytes.Repeat([]byte{0xa5}, 16)
	return tooltest.File(t, bytes.Join([][]byte{other, region, other}, nil))
}

func region(t *testing.T, form ubootenv.Form, v ...ubootenv.Var) []byte {
	t.Helper()
	b, err := form.Write(v, 64)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var at = []string{"--at", "0x10", "--size", "64"}

func with(args ...string) []string { return append(args, at...) }

func TestReads(t *testing.T) {
	in := flash(t, region(t, ubootenv.Form{}, ubootenv.Var{Name: "a", Value: "1"}, ubootenv.Var{Name: "b", Value: "x\ny=<"}))
	if got := tooltest.OK(t, root(), with("list", "--in", in)...); got != "a=1\nb=\"x\\ny=<\"\n" {
		t.Errorf("list printed %q", got)
	}
	want := `{
  "size": 64,
  "used": 17,
  "variables": [
    {
      "name": "a",
      "value": "1"
    },
    {
      "name": "b",
      "value": "x\ny=<"
    }
  ]
}
`
	if got := tooltest.OK(t, root(), with("list", "--json", "--in", in)...); got != want {
		t.Errorf("list --json printed %s", got)
	}
	if got := tooltest.OK(t, root(), with("get", "b", "--in", in)...); got != "x\ny=<\n" {
		t.Errorf("get printed %q", got)
	}
	tooltest.Fails(t, 1, root(), with("get", "c", "--in", in)...)
	tooltest.Fails(t, 1, root(), "list", "--in", in)                                 // the whole image is no region
	tooltest.Fails(t, 1, root(), "list", "--in", in, "--at", "0x10", "--size", "81") // longer than the image
	tooltest.Fails(t, 2, root(), "list", "--in", in+".none")
	tooltest.Fails(t, 2, root(), "list")
}

func TestChanges(t *testing.T) {
	a, b := ubootenv.Var{Name: "a", Value: "1"}, ubootenv.Var{Name: "b", Value: "2"}
	big := ubootenv.Form{BigEndian: true}
	for _, c := range []struct {
		name string
		form ubootenv.Form
		args []string
		want []ubootenv.Var
	}{
		{"set", ubootenv.Form{}, []string{"set", "c=x=y", "a=9"},
			[]ubootenv.Var{{Name: "a", Value: "9"}, b, {Name: "c", Value: "x=y"}}},
		{"delete", ubootenv.Form{}, []string{"delete", "a"}, []ubootenv.Var{b}},
		{"a word behind", ubootenv.Form{}, []string{"set", "--append", "a=quiet", "a=x"},
			[]ubootenv.Var{{Name: "a", Value: "1 quiet x"}, b}},
		{"a word before", ubootenv.Form{}, []string{"set", "--prepend", "a=quiet", "b=y"},
			[]ubootenv.Var{{Name: "a", Value: "quiet 1"}, {Name: "b", Value: "y 2"}}},
		{"set, big endian", big, []string{"set", "--big-endian", "b="}, []ubootenv.Var{a, {Name: "b"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := flash(t, region(t, c.form, a, b))
			before := tooltest.Read(t, in)
			want := tooltest.Read(t, flash(t, region(t, c.form, c.want...)))
			tooltest.OK(t, root(), with(append(c.args, "--in", in, "--out", in+".new")...)...)
			if !bytes.Equal(tooltest.Read(t, in), before) {
				t.Error("the image changed")
			}
			if !bytes.Equal(tooltest.Read(t, in+".new"), want) {
				t.Errorf("it wrote %q, want %q", tooltest.Read(t, in+".new"), want)
			}
			tooltest.OK(t, root(), with(append(c.args, "--in", in, "--in-place")...)...)
			if !bytes.Equal(tooltest.Read(t, in), want) {
				t.Error("in place it wrote something else")
			}
		})
	}
}

func TestRefusals(t *testing.T) {
	in := flash(t, region(t, ubootenv.Form{}, ubootenv.Var{Name: "a", Value: "1"}))
	before := tooltest.Read(t, in)
	for _, c := range []struct {
		name string
		code exitcode.Code
		args []string
	}{
		{"no room", 1, []string{"set", "b=" + strings.Repeat("x", 60), "--in-place"}},
		{"a name that is not there", 1, []string{"delete", "a", "b", "--in-place"}},
		{"--new over variables", 1, []string{"set", "b=1", "--new", "--in-place"}},
		{"a word for no variable", 1, []string{"set", "--append", "a=1", "b=1", "--in-place"}},
		{"behind and before", 2, []string{"set", "--append", "--prepend", "a=1", "--in-place"}},
		{"another byte order", 1, []string{"set", "b=1", "--big-endian", "--in-place"}},
		{"neither --out nor --in-place", 2, []string{"set", "b=1"}},
		{"both", 2, []string{"set", "b=1", "--in-place", "--out", in + ".new"}},
		{"--out is the image", 2, []string{"set", "b=1", "--out", in}},
		{"no value", 2, []string{"set", "b", "--in-place"}},
		{"no name", 2, []string{"set", "=b", "--in-place"}},
		{"copies that overlap", 2, []string{"set", "b=1", "--redundant", "0x20", "--in-place"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tooltest.Fails(t, c.code, root(), with(append(c.args, "--in", in)...)...)
			if !bytes.Equal(tooltest.Read(t, in), before) {
				t.Error("the image changed")
			}
			tooltest.NotThere(t, in+".new")
		})
	}
}

func TestNew(t *testing.T) {
	in := flash(t, bytes.Repeat([]byte{0xff}, 64))
	tooltest.Fails(t, 1, root(), with("set", "a=1", "--in-place", "--in", in)...)
	tooltest.Fails(t, 1, root(), with("delete", "a", "--in-place", "--in", in)...)
	tooltest.OK(t, root(), with("set", "a=1", "--new", "--in-place", "--in", in)...)
	want := tooltest.Read(t, flash(t, region(t, ubootenv.Form{}, ubootenv.Var{Name: "a", Value: "1"})))
	if !bytes.Equal(tooltest.Read(t, in), want) {
		t.Errorf("it wrote %q", tooltest.Read(t, in))
	}
}

// Behind the variables there may be a kernel, so nobody writes a first region without saying how long it is.
func TestNewNeedsSize(t *testing.T) {
	in := tooltest.File(t, append(bytes.Repeat([]byte{0xff}, 64), "kernel"...))
	before := tooltest.Read(t, in)
	tooltest.Fails(t, 2, root(), "set", "a=1", "--new", "--in-place", "--at", "0", "--in", in)
	if !bytes.Equal(tooltest.Read(t, in), before) {
		t.Error("the image changed")
	}
	tooltest.OK(t, root(), "set", "a=1", "--new", "--in-place", "--at", "0", "--size", "64", "--in", in)
	if got := tooltest.Read(t, in); !bytes.HasSuffix(got, []byte("kernel")) || len(got) != len(before) {
		t.Errorf("it wrote %q", got)
	}
}

func TestTwoCopies(t *testing.T) {
	erased := bytes.Repeat([]byte{0xff}, 32)
	old, newer, err := ubootenv.Form{}.WriteCopies(ubootenv.Vars{{Name: "n", Value: "old"}}, erased, erased)
	if err != nil {
		t.Fatal(err)
	}
	old[4], newer[4] = 6, 7 // the CRC is not of the flag
	in := flash(t, append(old, newer...))
	twice := []string{"--in", in, "--at", "16", "--size", "32", "--redundant", "48"}
	if got := tooltest.OK(t, root(), append(twice, "list", "--json")...); !strings.Contains(got, `"copy": 1,`) {
		t.Errorf("list printed %s", got)
	}
	tooltest.OK(t, root(), append(twice, "set", "n=x", "--in-place")...)
	b := tooltest.Read(t, in)
	for i, flag := range []byte{6, 7} {
		one := b[16+32*i:][:32]
		if one[4] != flag || !bytes.Equal(one[5:11], []byte("n=x\x00\x00\x00")) {
			t.Errorf("copy %d is %q", i, one)
		}
	}
	if got := tooltest.OK(t, root(), append(twice, "get", "n")...); got != "x\n" {
		t.Errorf("get printed %q", got)
	}
	tooltest.Fails(t, 2, root(), "list", "--in", in, "--redundant", "48")
}

func TestInterrupted(t *testing.T) {
	in := flash(t, region(t, ubootenv.Form{}, ubootenv.Var{Name: "a", Value: "1"}))
	tooltest.Interrupted(t, root, filepath.Dir(in), with("list", "--in", in)...)
	tooltest.Interrupted(t, root, filepath.Dir(in), with("set", "a=2", "--in", in, "--in-place")...)
}

// JSON has only text, so a script gets the bytes of what is none.
func TestListsBytes(t *testing.T) {
	in := flash(t, region(t, ubootenv.Form{}, ubootenv.Var{Name: "a", Value: "1"}, ubootenv.Var{Name: "b", Value: "\xff"}))
	got := tooltest.OK(t, root(), with("list", "--json", "--in", in)...)
	if strings.Count(got, `"bytes"`) != 1 || !strings.Contains(got, `"bytes": "Yj3/"`) { // b=, and 0xff
		t.Errorf("it printed %s", got)
	}
}
