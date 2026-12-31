// SPDX-License-Identifier: BSD-3-Clause

package yamlfile

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/sineferro/libhootl/files/bounded"
)

var (
	errTank = errors.New("not a tank")
	tanks   = Head{"zoo/v1", "Tank"}
)

type tank struct {
	APIVersion string          `yaml:"apiVersion" json:"apiVersion"`
	Kind       string          `yaml:"kind" json:"kind"`
	Litres     int             `yaml:"litres" json:"litres"`
	Small      uint8           `yaml:"small" json:"small"`
	Names      []string        `yaml:"names" json:"names"`
	Fish       map[string]fish `yaml:"fish" json:"fish"`
}

type fish struct {
	Fins *int `yaml:"fins" json:"fins"`
	Fed  bool `yaml:"fed" json:"fed"`
}

const headText = "apiVersion: zoo/v1\nkind: Tank\n"

func readTank(text string, most int) (*tank, error) {
	v := &tank{Litres: 7}
	return v, Read(strings.NewReader(text), most, tanks, errTank, v)
}

func TestRead(t *testing.T) {
	v, err := readTank(headText+"fish: {a: {fins: 3}}\nnames: [x]\n", 100)
	if err != nil || v.Litres != 7 || *v.Fish["a"].Fins != 3 || v.Names[0] != "x" {
		t.Errorf("%+v, %v", v, err)
	}
	if _, err := readTank(headText+"one: &a {fed: true}", len(headText)+18); !errors.Is(err, bounded.ErrTooLong) {
		t.Error(err)
	}
	v, err = readTank(headText+"names: ['false', \"true\", '5', a5]\n", 100)
	if err != nil || !slices.Equal(v.Names, []string{"false", "true", "5", "a5"}) {
		t.Errorf("%+v, %v", v, err)
	}
	broken := errors.New("broken")
	if err := Read(iotest.ErrReader(broken), 9, tanks, errTank, new(tank)); err != broken {
		t.Error(err)
	}
}

func TestRefused(t *testing.T) {
	const head = "the valid keys are "
	for _, c := range []struct {
		text string
		kind error
		says string
	}{
		{"", errEmpty, "holds no document"},
		{"# a word\n", errEmpty, "holds no document"},
		{headText + "---\n{", errDocuments, "holds more than one document"},
		{headText + "litres: [\n", errSyntax, "is not YAML: line "},
		{"zz: 1\n", errVersion, "has an unknown version: /apiVersion: missing, expected zoo/v1"},
		{"apiVersion:\n", errVersion, "has an unknown version: /apiVersion: missing, expected zoo/v1"},
		{"kind: Lion\nzz: 1\napiVersion: zoo/v2\n", errVersion,
			`has an unknown version: line 3: /apiVersion: "zoo/v2", expected zoo/v1`},
		{"apiVersion: [a]\n", errVersion, "has an unknown version: line 1: /apiVersion: a list, expected zoo/v1"},
		{"apiVersion: zoo/v1\nzz: 1\n", ErrKind, "has the wrong kind: /kind: missing, expected Tank"},
		{"apiVersion: zoo/v1\nzz: 1\nkind: Lion\n", ErrKind, `has the wrong kind: line 3: /kind: "Lion", expected Tank`},
		{"- a\n", errType, "has a value of the wrong type: line 1: a list, expected a mapping of keys to values"},
		{headText + "zz: 1\n", errUnknown,
			"has an unknown field: line 3: /zz: " + head + "apiVersion, fish, kind, litres, names, small"},
		{headText + "fish:\n  a/b:\n    fans: 1\n", errUnknown,
			"has an unknown field: line 5: /fish/a~1b/fans: " + head + "fed, fins"},
		{headText + "fish: {\"a\\nb\": {fans: 1}}\n", errUnknown, `line 3: /fish/"a\nb"/fans: ` + head},
		{headText + "litres: 1\nlitres: 2\n", errTwice, "has a duplicate key: line 4: /litres: it is on line 3 too"},
		{headText + "fish: {a: {}, a: {}}\n", errTwice, "has a duplicate key: line 3: /fish/a: it is on line 3 too"},
		{headText + "litres: many\n", errType,
			"has a value of the wrong type: line 3: /litres: text, expected a whole number that is not too large"},
		{headText + "small: 256\n", errType, "line 3: /small: a number, expected a whole number that is not too large"},
		{headText + "names:\n- a\n- {b: c}\n", errType, "line 5: /names/1: a mapping, expected text"},
		{headText + "names: a\n", errType, "line 3: /names: text, expected a list"},
		{headText + "fish: [a]\n", errType, "line 3: /fish: a list, expected a mapping of keys to values"},
		{headText + "fish: {a: {fed: 3}}\n", errType, "line 3: /fish/a/fed: a number, expected true or false"},
		{headText + "names: [a, false]\n", errType, "line 3: /names/1: false must be in quotes to be text"},
		{headText + "names: [&a b, *a]\n", errForm, "line 3: /names/0: an anchor, &a: write the value out in each place"},
		{headText + "litres: 1\nnames: *a\n", errSyntax, "is not YAML: unknown anchor 'a' referenced"},
		{headText + "fish: &a {b: *a}\n", errForm, "line 3: /fish: an anchor, &a: write the value out in each place"},
		{headText + "fish: {<<: {a: {}}}\n", errForm, "line 3: /fish/<<: a merge key, <<: write the keys themselves"},
		{headText + "names: [!mine a]\n", errForm, "line 3: /names/0: the tag !mine: leave it out"},
		{headText + "names: [!!binary YQ==]\n", errForm, "line 3: /names/0: the tag !!binary: leave it out"},
		{headText + "names: [a, null, b]\n", errType, "line 3: /names/1: nothing: write a value, or leave the entry out"},
		{headText + "names:\n- a\n-\n", errType, "line 5: /names/1: nothing"},
		{headText + "fish:\n  a:\n", errType, "line 4: /fish/a: nothing"},
		{headText + "litres: 010\n", errType,
			"line 3: /litres: 010, expected decimal digits with no 0 before them, or 0x and hexadecimal digits"},
		{headText + "fish: {a: {fins: 1_000}}\n", errType, "line 3: /fish/a/fins: 1_000, expected decimal digits"},
		{headText + "litres: 1.5\n", errType, "line 3: /litres: a number, expected a whole number that is not too large"},
		{headText + "small: 1.0\n", errType, "line 3: /small: a number, expected a whole number that is not too large"},
		{headText + "fish: {a: {fins: 1e1}}\n", errType, "line 3: /fish/a/fins: a number, expected a whole number"},
	} {
		_, err := readTank(c.text, 1000)
		if !errors.Is(err, c.kind) || !errors.Is(err, errTank) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%q: %v, want %s", c.text, err, c.says)
		}
	}
}

// The forms of a whole number. Those that are refused are read by YAML, some of them as another number than people do.
func TestWholeNumbers(t *testing.T) {
	for _, form := range []string{"0", "8", "255", "0x8", "0x08", "0xFf", "-8", "-0x10"} {
		if _, err := readTank(headText+"litres: "+form+"\n", 100); err != nil {
			t.Errorf("%s: %v", form, err)
		}
	}
	for _, form := range []string{"010", "00", "08", "0o10", "0b1000", "1_0", "0x1_0", "+8", "-010", "!!int '010'"} {
		v, err := readTank(headText+"litres: "+form+"\n", 100)
		if err == nil || !strings.Contains(err.Error(), "expected decimal digits") {
			t.Errorf("%s is %d, %v", form, v.Litres, err)
		}
	}
	var large struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
		Count      uint64 `yaml:"count"`
	}
	for form, fits := range map[string]bool{"18446744073709551615": true, "18446744073709551616": false} {
		err := Read(strings.NewReader("apiVersion: a/v1\nkind: Large\ncount: "+form), 100, Head{"a/v1", "Large"}, nil, &large)
		if (err == nil) != fits {
			t.Errorf("%s is %d, %v", form, large.Count, err)
		}
	}
}

// A file without apiVersion and kind has an empty Head.
func TestWithoutAHead(t *testing.T) {
	type garden struct {
		Kind  string `yaml:"kind"`
		Plots int    `yaml:"plots"`
	}
	for _, c := range []struct {
		head       Head
		text, says string
	}{
		{Head{}, "plots: 3", ""},
		{Head{}, "{plots: 3, kind: any}", ""},
		{Head{}, "plot: 3", "has an unknown field: line 1: /plot: the valid keys are kind, plots"},
		{Head{}, "- 3", "has a value of the wrong type: line 1: a list, expected a mapping"},
		{Head{}, "---\n", "holds no document"},
		{Head{Kind: "Garden"}, "{plots: 3, kind: Garden}", ""},
		{Head{Kind: "Garden"}, "plots: 3", "has the wrong kind: /kind: missing, expected Garden"},
		{Head{Version: "v1"}, "plots: 3", "has an unknown version: /apiVersion: missing, expected v1"},
	} {
		var g garden
		err := Read(strings.NewReader(c.text), 100, c.head, errTank, &g)
		if c.says == "" && (err != nil || g.Plots != 3) ||
			c.says != "" && (err == nil || !strings.HasPrefix(err.Error(), c.says)) {
			t.Errorf("%v, %q: %+v, %v; want %q", c.head, c.text, g, err, c.says)
		}
	}
}

func TestReadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tank.yaml")
	err := ReadFile(path, 100, tanks, errTank, new(tank))
	if !errors.Is(err, fs.ErrNotExist) || strings.Count(err.Error(), path) != 1 {
		t.Errorf("a file that is not there: %v", err)
	}
	for text, want := range map[string]string{
		headText + "litres: 3":              "",
		headText + "liters: 3":              path + " has an unknown field: line 3: /liters: the valid keys are ",
		headText + strings.Repeat(" ", 100): path + " is too long: the limit is 100 bytes",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		var v tank
		err := ReadFile(path, 100, tanks, errTank, &v)
		if want == "" && (err != nil || v.Litres != 3) ||
			want != "" && (!errors.Is(err, errTank) || !strings.HasPrefix(err.Error(), want)) {
			t.Errorf("%q: %+v, %v; want %q", text, v, err, want)
		}
	}
	if err := ReadFile(filepath.Dir(path), 100, tanks, errTank, new(tank)); !errors.Is(err, bounded.ErrNotRegular) {
		t.Errorf("a directory: %v", err)
	}
}

func TestAt(t *testing.T) {
	_, err := readTank("", 1)
	for want, err := range map[string]error{"a.yaml holds no document": err, "a.yaml: EOF": io.EOF,
		"a.yaml: b.yaml holds no document": At("b.yaml", err)} {
		if got := At("a.yaml", err); got.Error() != want {
			t.Errorf("%v, want %s", got, want)
		}
	}
}

func FuzzRead(f *testing.F) {
	for _, text := range []string{"", headText, headText + "fish: {a: {fins: x}}", headText + "fish: &a {<<: *a, b: *a}",
		headText + "names: [&a b, *a]", "a: *b", headText + "? [a]\n: b"} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		_, err := readTank(text, 1<<16)
		if err == nil {
			return
		}
		if !errors.Is(err, errTank) || strings.Contains(err.Error(), "yamlfile.") && !strings.Contains(text, "yamlfile.") {
			t.Error(err)
		}
	})
}
