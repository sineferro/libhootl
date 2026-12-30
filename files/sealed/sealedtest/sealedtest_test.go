// SPDX-License-Identifier: BSD-3-Clause

package sealedtest_test

import (
	"encoding/json"
	"encoding/json/jsontext"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock/duration"
	"github.com/sineferro/libhootl/files/sealed/sealedtest"
	_ "github.com/sineferro/libhootl/testing/reference" // whose flag is -update too
)

// heard keeps what a test is told instead of failing.
type heard struct {
	testing.TB
	said []string
}

func (*heard) Helper()                       {}
func (h *heard) Errorf(f string, all ...any) { h.said = append(h.said, fmt.Sprintf(f, all...)) }

func update(t *testing.T, on bool) {
	t.Helper()
	was := flag.Lookup("update").Value.String()
	if err := flag.Set("update", fmt.Sprint(on)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { flag.Set("update", was) })
}

const file = "testdata/state.txt"

type check func(t testing.TB, file string, version int, unseen map[string]string)

// form is what a check writes of its type, and what it says against that.
func form(t *testing.T, of check, unseen map[string]string) (string, []string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), file)
	update(t, true)
	h := &heard{TB: t}
	of(h, path, 1, unseen)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimPrefix(string(b), "version 1\n"), h.said
}

func TestVersion(t *testing.T) {
	type state struct{ A, B int }
	const (
		is      = "encoded by gob\n. struct\n.A int\n.B int\n"
		written = "version 7\n" + is
		changed = "version 7\nencoded by gob\n. struct\n.A int\n.C int\n"
	)
	for _, c := range []struct {
		name    string
		file    string // or none
		update  bool
		version int
		says    string // or nothing
		after   string // in the file, if it is another
	}{
		{name: "as it was", file: written, version: 7},
		{name: "as it was, to be written", file: written, update: true, version: 7},
		{name: "another field", file: changed, version: 7, says: "- .C int\n  + .B int\n"},
		{name: "another field, to be written", file: changed, update: true, version: 7, says: "its version has not"},
		{name: "another encoding", file: strings.Replace(written, "gob", "JSON", 1), update: true, version: 7,
			says: "- encoded by JSON\n  + encoded by gob\n"},
		{name: "another version", file: written, version: 8, says: "is of version 7, and the code has version 8"},
		{name: "another version, to be written", file: changed, update: true, version: 8, after: "version 8\n" + is},
		{name: "a version that begins as this one", file: strings.Replace(written, "7", "71", 1), version: 7,
			says: "is of version 71"},
		{name: "no file", version: 7, says: "-run '^TestVersion$/^no_file$' . -update"},
		{name: "no file, to be written", update: true, version: 7, after: written},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if c.file != "" {
				if err := os.Mkdir("testdata", 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(c.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			update(t, c.update)
			h := &heard{TB: t}
			sealedtest.Gob[state](h, file, c.version, nil)
			if said := strings.Join(h.said, ""); (said == "") != (c.says == "") || !strings.Contains(said, c.says) {
				t.Errorf("it says %q, want %q", said, c.says)
			}
			want := c.after
			if want == "" {
				want = c.file
			}
			if b, _ := os.ReadFile(file); string(b) != want {
				t.Errorf("the file has %q, want %q", b, want)
			}
		})
	}
}

type (
	node struct {
		Next *node
		Rows [3][2]uint8
	}
	number int
	custom struct{ A int }
	reads  struct{ A int }
	spoken struct{ A int }
	place  struct{ X, Y int }
	inner  struct{ Deep string }

	ofGob struct {
		Of     map[place][]node
		First  node
		When   time.Time
		Number number
		Any    []any
		Custom *custom
		Reads  map[string]reads
		Wait   *chan int
		small  int
		inner
	}
	Shared struct {
		ID   int `json:"id"`
		Name string
	}
	ofJSON struct {
		Of     map[string]*node `json:"of,omitzero"`
		Plain  bool             `doc:"on"`
		When   time.Time        `json:"when"`
		Num    number           `json:"num,string"`
		Raw    json.RawMessage  `json:"raw"`
		Any    any              `json:"any"`
		Spoken spoken           `json:"spoken"`
		Custom custom           // is not one to JSON
		Parts  []struct {
			Size int `json:"size"`
			gone int
		} `json:"parts"`
		Not    func()  `json:"-"`
		ID     string  `json:"id"`
		Named  *Shared `json:"named"`
		little int
		inner
		*Shared
		number
		More map[string]int `json:",embed"`
	}
)

func (custom) GobEncode() ([]byte, error)          { return nil, nil }
func (*custom) GobDecode([]byte) error             { return nil }
func (*reads) UnmarshalBinary([]byte) error        { return nil }
func (spoken) AppendText(b []byte) ([]byte, error) { return b, nil }

func TestForm(t *testing.T) {
	_, _ = ofGob{}.small, ofJSON{}.little
	for name, c := range map[string]struct {
		of     check
		want   string
		unseen map[string]string // with the word that is said without a reason
	}{
		"gob": {sealedtest.Gob[ofGob], `encoded by gob
. struct
.Any []interface
.Custom *sealedtest_test.custom, which encodes itself
.First struct
.First.Next *struct as .First
.First.Rows [3][2]uint8
.Number int
.Of map[struct][]struct
.Of{key}.X int
.Of{key}.Y int
.Of{}[].Next *struct as .Of{}[]
.Of{}[].Rows [3][2]uint8
.Reads map[string]sealedtest_test.reads, which encodes itself
.When time.Time
`, map[string]string{
			"sealedtest_test.ofGob.Any":    "interface",
			"sealedtest_test.ofGob.Custom": "encodes itself",
			"sealedtest_test.ofGob.Reads":  "encodes itself",
			"sealedtest_test.ofGob.Wait":   "not saved",
			"sealedtest_test.ofGob.small":  "not saved",
			"sealedtest_test.ofGob.inner":  "not saved",
		}},
		"JSON": {sealedtest.JSON[ofJSON], `encoded by JSON
. struct
.Custom struct
.Custom.A int
.Deep string
.Name string
.Plain bool
.any interface
.id string
.named *struct
.named.Name string
.named.id int
.num int,string
.of map[string]*struct,omitzero
.of{}.Next *struct as .of{}
.of{}.Rows [3][2]uint8
.parts []struct
.parts[].size int
.raw jsontext.Value, which encodes itself
.spoken sealedtest_test.spoken, which encodes itself
.when time.Time
`, map[string]string{
			"sealedtest_test.ofJSON.Raw":        "encodes itself",
			"sealedtest_test.ofJSON.Any":        "interface",
			"sealedtest_test.ofJSON.Spoken":     "encodes itself",
			"sealedtest_test.ofJSON.Parts.gone": "not saved",
			"sealedtest_test.ofJSON.little":     "not saved",
			"sealedtest_test.ofJSON.number":     "not saved",
			"sealedtest_test.ofJSON.More":       "any member",
			"sealedtest_test.Shared.ID":         "the name id",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			reasons := map[string]string{}
			for field := range c.unseen {
				reasons[field] = "it is known"
			}
			if got, said := form(t, c.of, reasons); got != c.want || len(said) != 0 {
				t.Errorf("it is\n%s\nand says %q, want\n%s", got, said, c.want)
			}
			for field, word := range c.unseen {
				reasons[field] = ""
				if _, said := form(t, c.of, reasons); len(said) != 1 || !strings.Contains(said[0], field+": ") ||
					!strings.Contains(said[0], word) {
					t.Errorf("without a reason for %s it says %q", field, said)
				}
				reasons[field] = "it is known"
			}
			reasons["house.Door"] = "it is gone"
			if _, said := form(t, c.of, reasons); len(said) != 1 || !strings.HasPrefix(said[0], "house.Door ") {
				t.Errorf("of a field that is not there it says %q", said)
			}
		})
	}
}

// What is not to be seen in a value of its own fails too.
func TestWholeUnseen(t *testing.T) {
	for name, of := range map[string]check{
		"sealedtest_test.custom": sealedtest.Gob[custom],
		"jsontext.Value":         sealedtest.JSON[jsontext.Value],
		"interface {}":           sealedtest.JSON[any],
	} {
		if _, said := form(t, of, nil); len(said) != 1 || !strings.HasPrefix(said[0], name+": ") {
			t.Errorf("%s: it says %q", name, said)
		}
	}
}

type (
	octet uint8
	outer struct{ In inner }
	loop  struct {
		*loop
		A int
	}
)

func TestSmallForms(t *testing.T) {
	_ = loop{}.loop
	for name, c := range map[string]struct {
		of   check
		want string // after the first two lines
		says string // or nothing
	}{
		"bytes are one text":                    {sealedtest.JSON[struct{ A []byte }], ".A []uint8\n", ""},
		"and may be a list if they have a type": {sealedtest.JSON[struct{ A []octet }], ".A []a type of uint8\n", ""},
		"which is one to gob":                   {sealedtest.Gob[struct{ A []octet }], ".A []uint8\n", ""},
		"embedded in itself": {sealedtest.JSON[loop], ".A int\n",
			"sealedtest_test.loop.loop: it is embedded in itself"},
		"embedded, and then a member of another": {sealedtest.JSON[struct {
			inner
			outer
		}], ".Deep string\n.In struct\n.In.Deep string\n", ""},
		"a list of functions": {sealedtest.Gob[struct{ A []func() }], ".A []func\n", ".A: a func cannot be saved"},
	} {
		got, said := form(t, c.of, nil)
		_, got, _ = strings.Cut(got, "\n. struct\n")
		if all := strings.Join(said, ""); got != c.want || (all == "") != (c.says == "") || !strings.Contains(all, c.says) {
			t.Errorf("%s: it is\n%s\nand says %q", name, got, said)
		}
	}
}

func TestFileThatCannotBeRead(t *testing.T) {
	update(t, false)
	h := &heard{TB: t}
	if sealedtest.Gob[int](h, t.TempDir(), 1, nil); len(h.said) != 1 || strings.Contains(h.said[0], "there is no") {
		t.Errorf("it says %q", h.said)
	}
}

// The names of types are in no file, so that another one changes nothing.
func TestNamesOfTypes(t *testing.T) {
	type door struct{ Open bool }
	type gate struct{ Open bool }
	one, _ := form(t, sealedtest.Gob[struct{ In []door }], nil)
	other, _ := form(t, sealedtest.Gob[struct{ In []gate }], nil)
	if one != other || !strings.Contains(one, ".In[].Open bool\n") {
		t.Errorf("%s\n%s", one, other)
	}
}

// The members that encoding/json makes of a type are those of the form.
// It needs no reason, though it encodes itself.
func TestADuration(t *testing.T) {
	type state struct{ For duration.Duration }
	for _, of := range []check{sealedtest.Gob[state], sealedtest.JSON[state]} {
		if got, said := form(t, of, nil); !strings.Contains(got, ".For duration.Duration\n") || len(said) > 0 {
			t.Errorf("%q, and it says %q", got, said)
		}
	}
}

func TestJSONAgrees(t *testing.T) {
	b, err := json.Marshal(ofJSON{Of: map[string]*node{"a": nil}, Raw: []byte("{}"), Shared: &Shared{}, Named: &Shared{}})
	if err != nil {
		t.Fatal(err)
	}
	var has map[string]any
	if err := json.Unmarshal(b, &has); err != nil {
		t.Fatal(err)
	}
	text, _ := form(t, sealedtest.JSON[ofJSON], nil)
	for line := range strings.Lines(text) {
		name, _, _ := strings.Cut(strings.TrimPrefix(line, "."), " ")
		if !strings.HasPrefix(line, ".") || name == "" || strings.ContainsAny(name, ".[{") {
			continue
		}
		if _, is := has[name]; !is {
			t.Errorf("JSON has no %q", name)
		}
		delete(has, name)
	}
	if len(has) != 0 {
		t.Errorf("the form has not %v", has)
	}
}
