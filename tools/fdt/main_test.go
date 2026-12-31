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

func TestValues(t *testing.T) {
	for _, c := range []struct{ text, bytes string }{
		{"", ""},
		{`"a"`, "a\x00"},
		{`"a b", "c\"\\"`, "a b\x00c\"\\\x00"},
		{"<0x1 0xffffffff>", "\x00\x00\x00\x01\xff\xff\xff\xff"},
		{"[00]", "\x00"},
		{"[61 00 00]", "a\x00\x00"},
		{"[07 00]", "\x07\x00"},
		{"<0x61620000>", "ab\x00\x00"},
	} {
		if got := format([]byte(c.bytes)); got != c.text {
			t.Errorf("format(%q) = %s, want %s", c.bytes, got, c.text)
		}
		if got, err := parse(c.text); err != nil || string(got) != c.bytes {
			t.Errorf("parse(%s) = %q, %v, want %q", c.text, got, err, c.bytes)
		}
	}
	for text, want := range map[string]string{
		`<1 0x10>,"a,<b" , [0Aff 1b]`: "\x00\x00\x00\x01\x00\x00\x00\x10a,<b\x00\x0a\xff\x1b",
		`""`:                          "\x00",
	} {
		if got, err := parse(text); err != nil || string(got) != want {
			t.Errorf("parse(%s) = %q, %v, want %q", text, got, err, want)
		}
	}
	for _, text := range []string{"a", `"a`, `"a" "b"`, `"a",`, ",", "<1", "<>", "<a>", "<-1>", "<4294967296>", "<1>>", "[0]",
		"[xx]", "[]", `"a\x00b"`, "1"} {
		if got, err := parse(text); err == nil {
			t.Errorf("parse(%s) = %q", text, got)
		}
	}
}

func FuzzValue(f *testing.F) {
	for _, s := range []string{`"a", "b"`, "<1 2>", "[00]", `"`, "<", "a\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_, _ = parse(s)
		if v, err := parse(format([]byte(s))); err != nil || string(v) != s {
			t.Errorf("%q is written %s, which reads as %q, %v", s, format([]byte(s)), v, err)
		}
	})
}

// board is an image with a tree at 16, made by the program.
func board(t *testing.T) string {
	t.Helper()
	path := tooltest.File(t, nil) + ".tree"
	tooltest.OK(t, root(), "new", "--size", "512", "--out", path)
	for _, args := range [][]string{
		{"add", "/chosen"}, {"set", "/", "model", `"a board"`}, {"set", "/chosen", "bootargs", `"quiet"`},
		{"set", "/chosen", "seed", "[" + strings.Repeat("a5", 65) + "]"}, {"set", "/chosen", "on", ""},
	} {
		tooltest.OK(t, root(), append(args, "--in", path, "--in-place")...)
	}
	return tooltest.File(t, joined("0123456789abcdef", string(tooltest.Read(t, path)), "behind"))
}

func joined(s ...string) []byte { return []byte(strings.Join(s, "")) }

func TestReads(t *testing.T) {
	in := board(t)
	if got := tooltest.OK(t, root(), "find", "--in", in); got != "0x10 512\n" {
		t.Errorf("find printed %q", got)
	}
	if got := tooltest.OK(t, root(), "find", "--json", "--in", in); got !=
		"[\n  {\n    \"at\": 16,\n    \"size\": 512\n  }\n]\n" {
		t.Errorf("find --json printed %q", got)
	}
	want := `/
    model = "a board"
/chosen
    bootargs = "quiet"
    seed (65 bytes)
    on
`
	if got := tooltest.OK(t, root(), "list", "--in", in, "--at", "16"); got != want {
		t.Errorf("list printed %s", got)
	}
	want = `{
  "size": 512,
  "nodes": [
    {
      "path": "/",
      "properties": [
        {
          "name": "model",
          "size": 8,
          "value": "\"a board\""
        }
      ]
    },
    {
      "path": "/chosen",
      "properties": [
        {
          "name": "bootargs",
          "size": 6,
          "value": "\"quiet\""
        },
        {
          "name": "seed",
          "size": 65
        },
        {
          "name": "on",
          "size": 0,
          "value": ""
        }
      ]
    }
  ]
}
`
	if got := tooltest.OK(t, root(), "list", "--json", "--in", in, "--at", "16"); got != want {
		t.Errorf("list --json printed %s", got)
	}
	if got := tooltest.OK(t, root(), "get", "/chosen", "bootargs", "--in", in, "--at", "16"); got != "\"quiet\"\n" {
		t.Errorf("get printed %q", got)
	}
	if got := tooltest.OK(t, root(), "get", "/chosen", "seed", "--raw", "--in", in, "--at", "16"); got !=
		strings.Repeat("\xa5", 65) {
		t.Errorf("get --raw printed %q", got)
	}
}

func TestSet(t *testing.T) {
	in := board(t)
	before := tooltest.Read(t, in)
	tooltest.OK(t, root(), "set", "/", "model", `"b board"`, "--in", in, "--at", "0x10", "--out", in+".new")
	want := bytes.Replace(before, []byte("a board"), []byte("b board"), 1)
	if !bytes.Equal(tooltest.Read(t, in+".new"), want) || !bytes.Equal(tooltest.Read(t, in), before) {
		t.Error("the new image is not the old one with another model")
	}
}

func TestRefusals(t *testing.T) {
	in := board(t)
	before := tooltest.Read(t, in)
	for _, c := range []struct {
		name string
		code exitcode.Code
		args []string
	}{
		{"no tree there", 1, []string{"list"}},
		{"past the end", 1, []string{"list", "--at", "0x10000"}},
		{"no such node", 1, []string{"get", "/none", "a", "--at", "16"}},
		{"no such property", 1, []string{"get", "/", "none", "--at", "16"}},
		{"no room", 1, []string{"set", "/", "a", "[" + strings.Repeat("00", 512) + "]", "--at", "16", "--in-place"}},
		{"a node that is there", 1, []string{"add", "/chosen", "--at", "16", "--in-place"}},
		{"no value", 2, []string{"set", "/", "model", "a board", "--at", "16", "--in-place"}},
		{"no flag for the output", 2, []string{"set", "/", "model", "", "--at", "16"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tooltest.Fails(t, c.code, root(), append(c.args, "--in", in)...)
			if !bytes.Equal(tooltest.Read(t, in), before) {
				t.Error("the image changed")
			}
		})
	}
	tooltest.Fails(t, 1, root(), "find", "--in", tooltest.File(t, []byte("no tree")))
	tooltest.Fails(t, 1, root(), "list", "--in", tooltest.File(t, before[16:200])) // cut
	tooltest.Fails(t, 2, root(), "new", "--size", "10", "--out", in+".new")
	tooltest.NotThere(t, in+".new")
}

func TestDelete(t *testing.T) {
	in := board(t)
	tooltest.OK(t, root(), "delete", "/chosen", "seed", "--in", in, "--at", "16", "--in-place")
	want := "/\n    model = \"a board\"\n/chosen\n    bootargs = \"quiet\"\n    on\n"
	if got := tooltest.OK(t, root(), "list", "--in", in, "--at", "16"); got != want {
		t.Errorf("list printed %s", got)
	}
	tooltest.Fails(t, 1, root(), "delete", "/chosen", "seed", "--in", in, "--at", "16", "--in-place")
}

func TestNodes(t *testing.T) {
	in := board(t)
	for _, args := range [][]string{{"compatible", `"a", "b"`}, {"reg", "<0 0x10 1>"}} {
		tooltest.OK(t, root(), append([]string{"set", "/chosen"}, append(args, "--in", in, "--at", "16", "--in-place")...)...)
	}
	for _, by := range [][]string{{"--compatible", "b"}, {"--reg", "0x10"}} {
		if got := tooltest.OK(t, root(), append(by, "nodes", "--in", in, "--at", "16")...); got != "/chosen\n" {
			t.Errorf("%v printed %q", by, got)
		}
	}
	tooltest.Fails(t, 1, root(), "nodes", "--reg", "1", "--in", in, "--at", "16")
	tooltest.Fails(t, 2, root(), "nodes", "--in", in, "--at", "16")
}

func TestInterrupted(t *testing.T) {
	in := board(t)
	tooltest.Interrupted(t, root, filepath.Dir(in), "find", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "list", "--at", "16", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "new", "--size", "512", "--out", in+".new")
	tooltest.Interrupted(t, root, filepath.Dir(in), "delete", "/chosen", "seed", "--at", "16", "--in", in, "--in-place")
}
