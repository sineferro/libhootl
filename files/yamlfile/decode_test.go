// SPDX-License-Identifier: BSD-3-Clause

package yamlfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

type own string

func (o *own) UnmarshalYAML(n *yaml.Node) error {
	if *o = own(n.Value); *o != "good" {
		return fmt.Errorf("line %d: %q is not good", n.Line, n.Value)
	}
	return nil
}

// It reads itself, so what stands for it is its own to judge.
type size int

func (s *size) UnmarshalYAML(n *yaml.Node) error {
	*s = size(len(n.Value))
	return nil
}

// It reads itself as a text.
type word uint8

func (w *word) UnmarshalText([]byte) error { *w = 1; return nil }

type ratio float64

func (r *ratio) UnmarshalYAML(n *yaml.Node) error { *r = 1; return nil }

type shared struct {
	Wide int `yaml:"wide"`
}

// What only this decoder reads: fields of another struct, keys that are numbers, times, and types that read themselves.
func TestOfYAML(t *testing.T) {
	type file struct {
		shared `yaml:",inline"`
		In     map[string]shared `yaml:"in"`
		Own    own               `yaml:"own"`
		Size   size              `yaml:"size"`
		For    *time.Duration    `yaml:"for"`
		At     time.Time         `yaml:"at"`
		Slots  map[int]string    `yaml:"slots"`
		Plain  string
		Word   word                `yaml:"word"`
		Ratio  ratio               `yaml:"ratio"`
		Any    any                 `yaml:"any"`
		Node   yaml.Node           `yaml:"node"`
		Marks  map[string]struct{} `yaml:"marks"`
		Owns   map[string]own      `yaml:"owns"`
		Few    []own               `yaml:"few"`
	}
	// Serials and versions are texts without quotes too.
	v, err := readTank(headText+"names: [12345, 007, 1.10, 28.99, no]\n", 100)
	if err != nil || !slices.Equal(v.Names, []string{"12345", "007", "1.10", "28.99", "no"}) {
		t.Errorf("%+v, %v", v, err)
	}
	for _, c := range []struct{ text, says string }{
		{"wide: 1\nin: {a: {wide: 2}}\nown: good\nsize: many\n" +
			"for: 5m\nat: 2026-01-31T12:00:00Z\nslots: {1: a}\nplain: b", ""},
		{"plain: !!str true", ""}, {"plain: 2026-01-31", ""}, {"plain: no", ""}, {"plain: null", ""},
		{"in: {7: {wide: 0x10}}", ""},
		{"word: 010\nratio: 1.5\nmarks: {a: }\nany: [010, null]\nnode: {a: [010, null]}\nin:\nwide: \n", ""},
		{"owns: {a: }", ""}, // it says itself whether nothing will do
		{"few: [good, ]", ""},
		{"few: [good, null]", "line 3: /few/1: nothing"},
		{"own: 1.10", "line 3: /own: 1.10, expected decimal digits"},
		{"size: 010", "line 3: /size: 010, expected decimal digits"},
		{"slots: {010: a}", "line 3: /slots/010: 010, expected decimal digits"},
		{"any: {a: 1, a: 2}", "line 3: /any/a: it is on line 3 too"},
		{"any: {a: &b 1}", "line 3: /any/a: an anchor, &b"},
		{"any: {&b a: 1}", "line 3: /any/a: an anchor, &b"},
		{"narrow: 1", "line 3: /narrow: the valid keys are any, apiVersion, at, few, for, in, kind, marks, node, own, owns, " +
			"plain, ratio, size, slots, wide, word"},
		{"in: {a: {narrow: 2}}", "line 3: /in/a/narrow: the valid keys are wide"},
		{"own: bad", `line 3: /own: "bad" is not good`},
		{"for: 010", "line 3: /for: a number, expected a length of time such as 5m"},
		{"for: 1.5", "line 3: /for: a number, expected a length of time such as 5m"},
		{"in: {7: {wide: x}}", "line 3: /in/7/wide: text, expected a whole number"},
		{"for: long", "line 3: /for: text, expected a length of time such as 5m"},
		{"at: noon", "line 3: /at: text, expected a time such as 2026-01-31T12:00:00Z"},
		{"slots: {a: b}", "line 3: /slots/a: text, expected a whole number"},
	} {
		var v struct {
			APIVersion string `yaml:"apiVersion"`
			Kind       string `yaml:"kind"`
			File       file   `yaml:",inline"`
		}
		err := Read(strings.NewReader(headText+c.text), 1000, tanks, errTank, &v)
		if c.says == "" && err != nil || c.says != "" && (!errors.Is(err, errTank) || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%q: %v, want %q", c.text, err, c.says)
		}
	}
}

// A list whose type has a fixed length is checked as any other, and the length too.
func TestArrays(t *testing.T) {
	type file struct {
		APIVersion string    `yaml:"apiVersion" json:"apiVersion"`
		Kind       string    `yaml:"kind" json:"kind"`
		Pos        [2]int    `yaml:"pos" json:"pos"`
		Names      [1]string `yaml:"names" json:"names"`
		Rooms      [1]shared `yaml:"rooms" json:"-"`
	}
	for text, says := range map[string]string{
		"pos: [8, 2]\nnames: [a]\nrooms: [{wide: 1}]": "",
		"pos: [010, 2]":      "line 3: /pos/0: 010, expected decimal digits",
		"pos: [1.0, 2]":      "line 3: /pos/0: a number, expected a whole number",
		"pos: [1, ]\n":       "line 3: /pos: a list of 1, expected a list of 2",
		"pos: [1, 2, 3]":     "line 3: /pos: a list of 3, expected a list of 2",
		"pos: [1, null]":     "line 3: /pos/1: nothing",
		"pos: 1":             "line 3: /pos: a number, expected a list",
		"names: [true]":      "line 3: /names/0: true must be in quotes to be text",
		"rooms: [{wild: 1}]": "line 3: /rooms/0/wild: the valid keys are wide",
	} {
		for name, d := range map[string]Decoder{"yaml": {}, "json": asJSON} {
			if name == "json" && strings.Contains(text, "rooms") {
				continue
			}
			var v file
			err := d.Read(strings.NewReader(headText+text), 200, tanks, errTank, &v)
			if says == "" && (err != nil || v.Pos != [2]int{8, 2} || v.Names[0] != "a" || v.Rooms[0].Wide != 1) ||
				says != "" && (err == nil || !strings.Contains(err.Error(), says)) {
				t.Errorf("%s: %q: %+v, %v; want %q", name, text, v, err, says)
			}
		}
	}
}

// The decoder of YAML puts the fields of a pointer into the file too, and into a map all keys that no field has.
func TestInline(t *testing.T) {
	type file struct {
		Version string         `yaml:"apiVersion"`
		Kind    string         `yaml:"kind"`
		More    *shared        `yaml:",inline"`
		Rest    map[string]int `yaml:",inline"`
	}
	for text, says := range map[string]string{
		"wide: 2\nhigh: 3": "",
		"wide: 010":        "line 3: /wide: 010, expected decimal digits",
		"high: 010":        "line 3: /high: 010, expected decimal digits",
		"high: x":          "line 3: /high: text, expected a whole number",
		"high: ":           "line 3: /high: nothing: write a value",
	} {
		var v file
		err := Read(strings.NewReader(headText+text), 200, tanks, errTank, &v)
		if says == "" && (err != nil || v.More.Wide != 2 || v.Rest["high"] != 3 || len(v.Rest) != 1) ||
			says != "" && (err == nil || !strings.Contains(err.Error(), says)) {
			t.Errorf("%q: %+v, %v; want %q", text, v, err, says)
		}
	}
}

// asJSON goes by the tags of JSON, leaves what is raw to others, and would write a number in its own form.
var asJSON = Decoder{
	Tag:    "json",
	AsItIs: func(t reflect.Type) bool { return t == reflect.TypeFor[json.RawMessage]() },
	Rewrites: func(n *yaml.Node) bool {
		_, err := strconv.ParseInt(n.Value, 0, 64)
		return n.Style&^yaml.FlowStyle == 0 && err == nil
	},
	Decode: func(_ []byte, root *yaml.Node, v any) error {
		var tree any
		if err := root.Decode(&tree); err != nil {
			return err
		}
		text, err := json.Marshal(tree)
		if err != nil {
			return err
		}
		if json.Unmarshal(text, v) != nil {
			return &yaml.TypeError{} // the words of the package json name types of Go
		}
		return nil
	},
}

func TestDecoder(t *testing.T) {
	type file struct {
		APIVersion string          `json:"apiVersion" yaml:"other"`
		Kind       string          `json:"kind"`
		Theirs     json.RawMessage `json:"theirs"`
		Wide       int             `json:"wide"`
		Names      []string        `json:"names"`
	}
	for _, c := range []struct{ text, says string }{
		{"theirs: {a: [1]}\nwide: 2\nnames: ['0x1f', a]\n", ""},
		{"theirs: {a: [1]}\nwide: x\n", "line 4: /wide: text, expected a whole number"},
		{"narrow: 1\n", "line 3: /narrow: the valid keys are apiVersion, kind, names, theirs, wide"},
		{"names: [0x1f]\n", "line 3: /names/0: 0x1f must be in quotes to be text"},
	} {
		var v file
		err := asJSON.Read(strings.NewReader(headText+c.text), 200, tanks, errTank, &v)
		switch {
		case c.says == "":
			if err != nil || string(v.Theirs) != `{"a":[1]}` || v.Wide != 2 || v.Names[0] != "0x1f" || v.Kind != "Tank" {
				t.Errorf("%q: %+v, %v", c.text, v, err)
			}
		case err == nil || !strings.Contains(err.Error(), c.says):
			t.Errorf("%q: %v, want %s", c.text, err, c.says)
		}
	}
}

type (
	base struct {
		Base   int `json:"base"`
		Both   int `json:"both"`
		Hidden int `json:"hidden"`
	}
	Other struct {
		Both  int `json:"both"`
		Other int
	}
	deep  struct{ Hidden string }
	word2 string
)

// With the tag json a field has the name that encoding/json gives it, so what one reads the other does too.
func TestNamesOfJSON(t *testing.T) {
	type file struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		base
		*Other
		Named Other `json:"named"`
		deep
		word2
		Hidden bool `json:"hidden"`
		Plain  int
		Never  int    `json:"-"`
		Inline shared `json:",inline"`
		under  int
	}
	const names = "Hidden, Inline, Other, Plain, apiVersion, base, hidden, kind, named"
	d := Decoder{Tag: "json", Decode: asJSON.Decode}
	read := func(text string) (v file, err error) {
		return v, d.Read(strings.NewReader(headText+text), 200, tanks, nil, &v)
	}
	v, err := read("base: 1\nOther: 2\nnamed: {both: 3, Other: 4}\nHidden: x\nhidden: true\nPlain: 5\nInline: {Wide: 7}\n")
	if err != nil || v.Base != 1 || v.Other.Other != 2 || v.Named != (Other{3, 4}) || v.deep.Hidden != "x" || !v.Hidden ||
		v.Plain != 5 || v.Inline.Wide != 7 {
		t.Errorf("%+v, %v", v, err)
	}
	// Two embedded structs have a member both, so encoding/json reads neither. It takes names in other letters too, which would
	// let a file have a key twice.
	for _, name := range []string{"both", "plain", "Never", "under", "word2", "Kind", "inline"} {
		if _, err := read(name + ": 1\n"); err == nil || !strings.HasSuffix(err.Error(), "/"+name+": the valid keys are "+names) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_ = v.under + len(v.word2)
}

type (
	left  struct{ shared }
	right struct {
		shared
		*right
	}
	byName struct{ Size int }
	byTag  struct {
		Is string `json:"Size"`
	}
)

// A struct that two others embed, one that embeds itself, a field that hides one that is deeper, and one that has its name by a
// tag.
func TestNamesOfJSONThatAreHidden(t *testing.T) {
	type file struct {
		left
		right
		Near int
	}
	if got := fieldsOfJSON(reflect.TypeFor[file]()); len(got) != 1 || got["Near"] == nil {
		t.Errorf("it has %v", got)
	}
	if got := fieldsOfJSON(reflect.TypeFor[right]()); len(got) != 1 || got["Wide"] == nil {
		t.Errorf("it has %v", got)
	}
	for _, t1 := range []reflect.Type{
		reflect.TypeFor[struct {
			byName
			Size string
		}](),
		reflect.TypeFor[struct {
			byName
			byTag
		}](),
		reflect.TypeFor[struct {
			byTag
			byName
		}](),
	} {
		if got := fieldsOfJSON(t1)["Size"]; got != reflect.TypeFor[string]() {
			t.Errorf("%v has a Size that is %v", t1, got)
		}
	}
}

// YAML reads 010 as 8 for a field that takes fractions too.
func TestFractions(t *testing.T) {
	type file struct {
		Version string    `yaml:"apiVersion"`
		Kind    string    `yaml:"kind"`
		Part    *float64  `yaml:"part"`
		Parts   []float32 `yaml:"parts"`
	}
	for form, want := range map[string]float64{"0.5": 0.5, "8": 8, "-8": -8, "0x10": 16, "1e3": 1000, "0": 0,
		"-1.50": -1.5, ".5": 0.5, "2.": 2, "1.5e-1": 0.15} {
		var v file
		if err := Read(strings.NewReader(headText+"part: "+form), 100, tanks, errTank, &v); err != nil || *v.Part != want {
			t.Errorf("%s: %+v, %v", form, v, err)
		}
	}
	for _, form := range []string{"part: 010", "part: -010", "part: 1_000", "part: 0b11", "parts: [1.5, 0o10]",
		"part: 1_0.5", "part: 1.5_0", "part: +1.5", "part: 08.5", "part: 08", "part: .inf", "parts: [.nan]"} {
		var v file
		err := Read(strings.NewReader(headText+form), 100, tanks, errTank, &v)
		if err == nil || !strings.Contains(err.Error(), "expected decimal digits") {
			t.Errorf("%s: %+v, %v", form, v, err)
		}
	}
}
