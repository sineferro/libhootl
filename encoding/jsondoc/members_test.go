// SPDX-License-Identifier: BSD-3-Clause

package jsondoc_test

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

// readObjects are objects and the names of their members, in order.
var readObjects = []struct {
	body  string
	names []string
}{
	{`{}`, nil},
	{`{"a":1}`, []string{"a"}},
	{` { "a" : 1 , "b":{"c":[1,{"d":2}]},"e":null } `, []string{"a", "b", "e"}},
	{`{"\u0041":"x","B\"":[]}`, []string{"A", `B"`}},
	{`{"Members":[{"@odata.id":"/a"},{"@odata.id":"/b"}],"Members@odata.count":2}`,
		[]string{"Members", "Members@odata.count"}},
}

// unreadObjects are bodies Members refuses: no object, more than one value, cut short, a name given twice at any
// depth, or past the nesting bound.
var unreadObjects = []string{
	``, `[]`, `"a"`, `1`, `{} {}`, `{"a":1}x`, `{"a":`, `{"a"}`, `{"a":1,"a":2}`, `{"a":1,"\u0061":2}`,
	`{"x":{"a":1,"a":2}}`, `{"x":[{"a":1,"a":2}]}`, "{\"a\":\"\xff\"}", `{"a":` + strings.Repeat("[", 100000),
}

func TestMembers(t *testing.T) {
	t.Run("an object reads as its members, each by where its key and value sit", func(t *testing.T) {
		for _, c := range readObjects {
			body := []byte(c.body)
			got, err := jsondoc.Members(body)
			if err != nil {
				t.Errorf("Members(%s): %v", c.body, err)
				continue
			}
			var names []string
			for _, m := range got {
				names = append(names, m.Name)
				var key string
				if err := jsonUnquote(body[m.Key.Start:m.Key.End], &key); err != nil || key != m.Name {
					t.Errorf("Members(%s): the key span of %q holds %q", c.body, m.Name, body[m.Key.Start:m.Key.End])
				}
				if v := jsontext.Value(body[m.Value.Start:m.Value.End]); !v.IsValid() {
					t.Errorf("Members(%s): the value span of %q holds %q", c.body, m.Name, v)
				}
			}
			if !slices.Equal(names, c.names) {
				t.Errorf("Members(%s) names %q, want %q", c.body, names, c.names)
			}
		}
	})
	t.Run("anything but one object with each name once is refused", func(t *testing.T) {
		for _, body := range unreadObjects {
			if got, err := jsondoc.Members([]byte(body)); !errors.Is(err, jsondoc.ErrShape) {
				t.Errorf("Members(%.40q) = %v, %v; want ErrShape", body, got, err)
			}
		}
	})
}

func jsonUnquote(b []byte, out *string) error {
	tok, err := jsontext.NewDecoder(bytes.NewReader(b)).ReadToken()
	if err != nil {
		return err
	}
	*out = tok.String()
	return nil
}

func FuzzMembers(f *testing.F) {
	for _, c := range readObjects {
		f.Add([]byte(c.body))
	}
	for _, b := range unreadObjects {
		f.Add([]byte(b))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		ms, err := jsondoc.Members(body)
		if err != nil {
			if !errors.Is(err, jsondoc.ErrShape) {
				t.Fatalf("refused with %v, want ErrShape", err)
			}
			return
		}
		if !jsontext.Value(body).IsValid() {
			t.Fatalf("%.80q read although jsontext refuses it", body)
		}
		seen := map[string]bool{}
		at := 0
		for _, m := range ms {
			if seen[m.Name] || m.Key.Start < at || m.Key.End > m.Value.Start || m.Value.End > len(body) {
				t.Fatalf("member %q at %+v out of order or repeated", m.Name, m)
			}
			seen[m.Name] = true
			at = m.Value.End
			var key string
			if err := jsonUnquote(body[m.Key.Start:m.Key.End], &key); err != nil || key != m.Name {
				t.Fatalf("the key span of %q holds %q", m.Name, body[m.Key.Start:m.Key.End])
			}
		}
	})
}

func TestIndex(t *testing.T) {
	ms, err := jsondoc.Members([]byte(`{"a":1,"b":2}`))
	if err != nil || jsondoc.Index(ms, "b") != 1 || jsondoc.Index(ms, "c") != -1 {
		t.Errorf("Index over %+v, %v", ms, err)
	}
}

func TestElements(t *testing.T) {
	t.Run("an array reads as its elements, each by where it sits", func(t *testing.T) {
		for _, c := range []struct {
			array string
			want  []string
		}{
			{`[]`, nil}, {`[ 1 , {"a":[2]} ,"x",null ]`, []string{`1`, `{"a":[2]}`, `"x"`, `null`}},
			{`[{"@odata.id":"/a"},{"@odata.id":"/b"}]`, []string{`{"@odata.id":"/a"}`, `{"@odata.id":"/b"}`}},
		} {
			spans, err := jsondoc.Elements([]byte(c.array))
			var got []string
			for _, sp := range spans {
				got = append(got, c.array[sp.Start:sp.End])
			}
			if err != nil || !slices.Equal(got, c.want) {
				t.Errorf("Elements(%s) = %q, %v; want %q", c.array, got, err, c.want)
			}
		}
	})
	t.Run("anything but one array of readable values is refused", func(t *testing.T) {
		for _, array := range []string{``, `{}`, `1`, `[] []`, `[1]x`, `[1,`, `[1 2]`, `[{"a":1,"a":2}]`,
			"[\"\xff\"]", strings.Repeat("[", 100000)} {
			if got, err := jsondoc.Elements([]byte(array)); !errors.Is(err, jsondoc.ErrShape) {
				t.Errorf("Elements(%.40q) = %v, %v; want ErrShape", array, got, err)
			}
		}
	})
}

func FuzzElements(f *testing.F) {
	f.Add([]byte(`[ 1 , {"a":[2]} ,"x",null ]`))
	f.Add([]byte(`[{"a":1,"a":2}]`))
	f.Add([]byte(`[1 2]`))
	f.Fuzz(func(t *testing.T, array []byte) {
		spans, err := jsondoc.Elements(array)
		if err != nil {
			if !errors.Is(err, jsondoc.ErrShape) {
				t.Fatalf("refused with %v, want ErrShape", err)
			}
			return
		}
		at := 0
		for _, sp := range spans {
			if sp.Start < at || sp.End > len(array) || !jsontext.Value(array[sp.Start:sp.End]).IsValid() {
				t.Fatalf("element at %+v of %.80q", sp, array)
			}
			at = sp.End
		}
	})
}

// Nobody who forgets the error can take the start of a broken document for the whole.
func TestNothingWithAnError(t *testing.T) {
	if got, err := jsondoc.Members([]byte(`{"a":1}}`)); got != nil || err == nil {
		t.Errorf("members %v, %v", got, err)
	}
	if got, err := jsondoc.Elements([]byte(`["a"]]`)); got != nil || err == nil {
		t.Errorf("elements %v, %v", got, err)
	}
}
