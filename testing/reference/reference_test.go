// SPDX-License-Identifier: BSD-3-Clause

package reference

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/sineferro/libhootl/api/eventlog"
)

// said keeps what a test is told instead of failing.
type said struct {
	testing.TB
	errors []string
}

func (s *said) Helper()                   {}
func (s *said) Errorf(f string, a ...any) { s.errors = append(s.errors, fmt.Sprintf(f, a...)) }

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMatches(t *testing.T) {
	root := t.TempDir()
	below := filepath.Join(root, "a", "b")
	for _, dir := range []string{below, filepath.Join(root, "docs", "reference")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(root, "go.mod"), "module house\n")
	t.Chdir(below)
	is := func(text string) int {
		var s said
		s.TB = t
		Matches(&s, "page.md", text)
		return len(s.errors)
	}
	if is("one") != 1 {
		t.Error("a page that is not there passes")
	}
	if err := flag.Set("update", "true"); err != nil {
		t.Fatal(err)
	}
	written := is("one")
	if err := flag.Set("update", "false"); err != nil {
		t.Fatal(err)
	}
	if written != 0 || is("one") != 0 || is("two") != 1 {
		t.Error("-update does not write the page, or another text than its own passes")
	}
	const page = "<!-- Generated from the code by make reference. Do not edit. -->\n\none"
	if has, err := os.ReadFile(filepath.Join(root, "docs", "reference", "page.md")); err != nil || string(has) != page {
		t.Errorf("the page is %q, %v", has, err)
	}
	var s said
	s.TB = t
	write(t, filepath.Join(root, "docs", "reference", "api.json"), "{}")
	if Matches(&s, "api.json", "{}"); len(s.errors) != 0 {
		t.Errorf("a file that is no Markdown: %q", s.errors)
	}
}

type (
	house struct {
		// Name is
		// its name.
		Name  string `json:"name,omitempty"`
		Rooms []room `json:"rooms"` // not a doc comment
		// Door is its door.
		Door *room `json:"door"`
		// Gate has no name of its own.
		Gate struct {
			// Wide is how wide it is.
			Wide float32 `json:"wide"`
		} `json:"gate"`
		letters `json:"-"`
		// Yard is an embedded one.
		Yard     `json:"yard"`
		Hidden   int `json:"-"`
		Untagged int
	}
	room struct {
		width, length int
		// Doors is how many.
		Doors int `json:"doors"`
	}

	Yard struct {
		// Trees is how many.
		Trees int `json:"trees"`
	}
	letters string
	count   uint16
	code    uint8
	kinds   struct {
		// A.
		Bool bool `json:"bool" yaml:"bool"`
		// A.
		Letters letters `json:"letters" yaml:"letters"`
		// A.
		Count count `json:"count" yaml:"count"`
		// A.
		Small int8 `json:"small" yaml:"small"`
		// A.
		Large uint64 `json:"large" yaml:"large"`
		// A.
		Part float64 `json:"part" yaml:"part"`
		// A.
		At time.Time `json:"at" yaml:"at"`
		// A.
		For time.Duration `json:"for" yaml:"for"`
		// A.
		Bytes []byte `json:"bytes" yaml:"bytes"`
		// A.
		Pair [2]int32 `json:"pair" yaml:"pair"`
		// A.
		Table [][]letters `json:"table" yaml:"table"`
		// A.
		Raw json.RawMessage `json:"raw" yaml:"raw"`
		// A.
		Any any `json:"any" yaml:"any"`
		// A.
		By map[string]int `json:"by" yaml:"by"`
		// A.
		Mark struct{} `json:"mark" yaml:"mark"`
		// A.
		Code *code `json:"code" yaml:"code"`
		// A.
		Address netip.Addr `json:"address" yaml:"address"`
	}

	tree struct {
		// Name is its name.
		Name string `json:"name"`
		// Below is what grows on it.
		Below []tree `json:"below"`
		// Beside is another.
		Beside *tree `json:"beside"`
	}
)

func (*code) UnmarshalYAML(func(any) error) error { return nil }

func TestMembers(t *testing.T) {
	for name, c := range map[string]struct {
		members func(testing.TB) string
		want    string // the rows
		says    []string
	}{
		"a struct in a struct": {func(t testing.TB) string { return Members[house](t, "json") },
			"| `name` | text | Name is its name. |\n| `rooms[].doors` | number | Doors is how many. |\n" +
				"| `door` | object | Door is its door. |\n| `door.doors` | number | Doors is how many. |\n" +
				"| `gate` | object | Gate has no name of its own. |\n| `gate.wide` | number | Wide is how wide it is. |\n" +
				"| `yard` | object | Yard is an embedded one. |\n| `yard.trees` | number | Trees is how many. |\n",
			[]string{"rooms has no comment that says what it is"}},
		"one that contains itself": {func(t testing.TB) string { return Members[tree](t, "json") },
			"| `name` | text | Name is its name. |\n| `below` | list of object | Below is what grows on it. |\n" +
				"| `beside` | object | Beside is another. |\n", nil},
		"the kinds of JSON": {func(t testing.TB) string { return Members[kinds](t, "json") },
			rows("bool", "true or false", "letters", "text", "count", "number", "small", "number", "large", "number",
				"part", "number", "at", "time", "for", "number", "bytes", "text in base64", "pair", "list of number",
				"table", "list of list of text", "raw", "any value", "any", "any value", "by", "object", "mark", "object",
				"code", "number", "address", "text"), nil},
		"the kinds of YAML": {func(t testing.TB) string { return Members[kinds](t, "yaml") },
			rows("bool", "true or false", "letters", "text", "count", "number", "small", "number", "large", "number",
				"part", "number", "at", "time", "for", "length of time", "bytes", "list of number", "pair", "list of number",
				"table", "list of list of text", "raw", "any value", "any", "any value", "by", "object", "mark", "object",
				"code", "text", "address", "text"), nil},
		"a struct without members": {func(t testing.TB) string { return Members[house](t, "yaml") }, "",
			[]string{"reference.house is no struct with members"}},
		"no struct": {func(t testing.TB) string { return Members[letters](t, "json") }, "",
			[]string{"reference.letters is no struct with members"}},
		"a type that no file has": {func(t testing.TB) string {
			type odd struct {
				// A.
				Do func() `json:"do"`
			}
			return Members[odd](t, "json")
		}, rows("do", "nothing"), []string{"do is a func(), which no value of a file can be"}},
		"a struct of another package": {func(t testing.TB) string {
			type report struct {
				// A.
				Event eventlog.Changes[int] `json:"event"`
			}
			return Members[report](t, "json")
		}, rows("event", "object"), []string{
			"event is a eventlog.Changes[int], which this package does not declare as a struct"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := said{TB: t}
			if got := c.members(&s); got != c.want {
				t.Errorf("the rows are\n%swant\n%s", got, c.want)
			}
			if !slices.Equal(s.errors, c.says) {
				t.Errorf("it says %q, want %q", s.errors, c.says)
			}
		})
	}
}

// rows is those of members by their names and kinds, each with the comment "A."
func rows(of ...string) (all string) {
	for i := 0; i < len(of); i += 2 {
		all += "| `" + of[i] + "` | " + of[i+1] + " | A. |\n"
	}
	return all
}
