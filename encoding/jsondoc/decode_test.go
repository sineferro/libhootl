// SPDX-License-Identifier: BSD-3-Clause

package jsondoc_test

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

type record struct {
	Name  string               `json:"Name"`
	Count int                  `json:"Count"`
	Inner *struct{ ID string } `json:"Inner"`
	Tags  []string             `json:"Tags"`
}

func TestDecode(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		want record
		bad  bool
	}{
		{"an object", `{"Name":"a","Count":3,"Tags":["x"]}`, record{Name: "a", Count: 3, Tags: []string{"x"}}, false},
		{"an unknown member is ignored", `{"Name":"a","Other":1}`, record{Name: "a"}, false},
		{"a name of another case is no member", `{"name":"a","COUNT":3}`, record{}, false},
		{"a name given twice", `{"Name":"a","Name":"b"}`, record{}, true},
		{"a name given twice with one value", `{"Name":"a","Name":"a"}`, record{}, true},
		{"an unknown name given twice", `{"Other":1,"Other":2}`, record{}, true},
		{"a name given twice below", `{"Inner":{"ID":"a","ID":"b"}}`, record{}, true},
		{"two names that differ by case", `{"Name":"a","name":"b"}`, record{Name: "a"}, false},
		{"a value of the wrong type", `{"Count":"3"}`, record{}, true},
		{"a fraction for an integer", `{"Count":3.5}`, record{}, true},
		{"more after the value", `{"Name":"a"} {}`, record{}, true},
		{"text that is no JSON", `{"Name":`, record{}, true},
		{"invalid UTF-8", "{\"Name\":\"\xff\"}", record{}, true},
		{"nothing", ``, record{}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got record
			err := jsondoc.Decode([]byte(c.body), &got)
			if c.bad {
				if !errors.Is(err, jsondoc.ErrDecode) {
					t.Fatalf("err = %v, want ErrDecode", err)
				}
				return
			}
			if err != nil || got.Name != c.want.Name || got.Count != c.want.Count || len(got.Tags) != len(c.want.Tags) {
				t.Errorf("got %+v, %v; want %+v", got, err, c.want)
			}
		})
	}
}

func TestDecodeErrorIsFixed(t *testing.T) {
	var s string
	err := jsondoc.Decode([]byte(`"`+"\xfe\xfeSECRET"+`"`), &s)
	if err == nil || strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "\xfe") {
		t.Errorf("an error that quotes the body: %v", err)
	}
}

func FuzzDecode(f *testing.F) {
	for _, s := range []string{`{"Name":"a","Count":3}`, `{"Name":"a","Name":"b"}`, `[1,2]`, `"x"`, `null`,
		`{"Inner":{"ID":"x"}}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		var d record
		err := jsondoc.Decode(body, &d)
		if err != nil && !errors.Is(err, jsondoc.ErrDecode) {
			t.Fatalf("an error that is not ErrDecode: %v", err)
		}
	})
}

func TestFaulty(t *testing.T) {
	for body, want := range map[string]bool{
		`{"A":1,"B":{"C":[1,2]}}`: false, `{"A":1e400}`: false, `not JSON`: false, ``: false, `{"A":`: false,
		`{"A":1,"A":2}`: true, `{"A":{"B":1,"B":1}}`: true, "{\"A\":\"\xff\"}": true, `{"A":"\ud800"}`: true,
		`{"A":{"B":1},"C":{"B":1}}`: false, `[{"A":1},{"A":1}]`: false, `{"A":[{"B":1}],"B":1}`: false,
	} {
		if got := jsondoc.Faulty([]byte(body)); got != want {
			t.Errorf("Faulty(%q) = %v, want %v", body, got, want)
		}
	}
	// The names of the objects open at once are what the check holds, so past a bound they are refused, however the
	// body is shaped: the bound, not the body, sets what the check costs.
	// names is an object of n names under one member, or with closed, n names in objects of two in an array.
	names := func(n int, closed bool) []byte {
		var b strings.Builder
		b.WriteString(map[bool]string{false: `{"in":{`, true: `{"in":[{`}[closed])
		for i := range n {
			switch {
			case i > 0 && closed && i%2 == 0:
				b.WriteString("},{")
			case i > 0:
				b.WriteByte(',')
			}
			b.WriteString(`"n` + strconv.Itoa(i) + `":0`)
		}
		b.WriteString(map[bool]string{false: "}}", true: "}]}"}[closed])
		return []byte(b.String())
	}
	for _, c := range []struct {
		name string
		body []byte
		want bool
	}{
		{"one object at the bound", names(jsondoc.MaxNamesHeld-1, false), false},
		{"one object past it", names(jsondoc.MaxNamesHeld, false), true},
		{"many closed objects of more names in all", names(4*jsondoc.MaxNamesHeld, true), false},
	} {
		if got := jsondoc.Faulty(c.body); got != c.want {
			t.Errorf("%s: Faulty = %v, want %v", c.name, got, c.want)
		}
	}
}

// A strict body is told without a string made of each of its names.
func TestFaultyAllocates(t *testing.T) {
	var b strings.Builder
	for i := range 10000 {
		b.WriteString(`,{"Name` + strconv.Itoa(i) + `":0,"Other` + strconv.Itoa(i) + `":0}`)
	}
	body := []byte("[" + b.String()[1:] + "]")
	if n := testing.AllocsPerRun(5, func() {
		if jsondoc.Faulty(body) {
			t.Fatal("a strict body is refused")
		}
	}); n > 1000 {
		t.Errorf("checking a body of 20000 names allocates %v times", n)
	}
}

// FuzzFaulty holds the strict check to the strict reader's own view of a value: what a tolerant reader takes is
// refused exactly when the strict one finds it no valid value.
func FuzzFaulty(f *testing.F) {
	for _, s := range []string{`{"A":1}`, `{"A":1e400}`, `{"A":1,"A":2}`, "{\"A\":\"\xff\"}", `{"A":"\ud800"}`, `x`, ``} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		want := json.Valid(body) && !jsontext.Value(body).IsValid()
		if got := jsondoc.Faulty(body); got != want {
			t.Fatalf("Faulty(%q) = %v, want %v", body, got, want)
		}
	})
}
