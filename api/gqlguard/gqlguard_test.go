// SPDX-License-Identifier: BSD-3-Clause

package gqlguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

const houseSchema = `
schema {query: Query}
type Query {
	room(name: String!): Room
	rooms(names: [String!]): [Room!]!
	broken: String
	slow: String
}
type Room {name: String! next: Room! note: String!}
`

var house = New(houseSchema, &root{}, 2<<20)

// rooms are asked about: their names, each beside the one after it.
type rooms struct {
	*Budget
	names []string
	slow  func()
}

type root struct{}

func (root) Room(ctx context.Context, a struct{ Name string }) *room {
	q := About[*rooms](ctx)
	if i := slices.Index(q.names, a.Name); i >= 0 && q.Visit(1) {
		return &room{q, i}
	}
	return nil
}

func (root) Rooms(ctx context.Context, a struct{ Names *[]string }) []*room {
	q := About[*rooms](ctx)
	all := []*room{}
	if a.Names != nil && !q.Visit(len(*a.Names)) || !q.Visit(len(q.names)) {
		return all
	}
	for i, name := range q.names {
		if a.Names == nil || slices.Contains(*a.Names, name) {
			all = append(all, &room{q, i})
		}
	}
	return all
}

func (root) Broken() *string { panic("a fault") }

func (root) Slow(ctx context.Context) *string {
	About[*rooms](ctx).slow()
	return nil
}

type room struct {
	q *rooms
	i int
}

func (r *room) Name() string { return r.q.Text(r.q.names[r.i]) }
func (r *room) Note() string { return r.q.Text(strings.Repeat("n", 1000)) }
func (r *room) Next() *room {
	r.q.Visit(1)
	return &room{r.q, (r.i + 1) % len(r.q.names)}
}

func of(n int) func(*Budget) any {
	return func(b *Budget) any {
		q := &rooms{Budget: b, slow: func() {}}
		for i := range n {
			q.names = append(q.names, fmt.Sprintf("r%d", i))
		}
		return q
	}
}

// asking is the context of a question of 4 rooms, for what is beneath Ask.
func asking(t *testing.T, text string) context.Context {
	b := house.budget(text, func(error) {})
	return context.WithValue(t.Context(), asked{}, question{b, of(4)(b)})
}

// reads is what clients ask to read a schema, by nine types within one another.
var reads = `query IntrospectionQuery {__schema {queryType {name} mutationType {name} subscriptionType {name}
	types {...FullType} directives {name description locations args {...InputValue}}}}
	fragment FullType on __Type {kind name description fields(includeDeprecated: true) {name description
	args {...InputValue} type {...TypeRef} isDeprecated deprecationReason} inputFields {...InputValue}
	interfaces {...TypeRef} enumValues(includeDeprecated: true) {name description isDeprecated deprecationReason}
	possibleTypes {...TypeRef}}
	fragment InputValue on __InputValue {name description type {...TypeRef} defaultValue}
	fragment TypeRef on __Type {kind name` + strings.Repeat(" ofType {kind name", 9) + strings.Repeat("}", 10)

func numbered(n int, each string) string {
	var all strings.Builder
	for i := range n {
		fmt.Fprintf(&all, each, i)
	}
	return all.String()
}

func TestLimits(t *testing.T) {
	deep := func(n int) string {
		return `{room(name: "r0") {` + strings.Repeat("next {", n) + "name" + strings.Repeat("}", n) + "}}"
	}
	chain := func(definitions int) string {
		all := "{room(name: \"r0\") {name ...F2}}"
		for i := 2; i <= definitions; i++ {
			all += fmt.Sprintf(" fragment F%d on Room {name", i)
			if i < definitions {
				all += fmt.Sprintf(" ...F%d", i+1)
			}
			all += "}"
		}
		return all
	}
	small := New(houseSchema, &root{}, 3000)
	for _, c := range []struct {
		name, question string
		of             *Schema
		rooms          int
		want           error
	}{
		{"as deep as may be", deep(14), house, 4, nil},
		{"one deeper", deep(15), house, 4, ErrDeep},
		{"round and round", `{rooms {...F}} fragment F on Room {next {...F}}`, house, 4, ErrDeep},
		{"what a client reads the schema by", reads, house, 4, nil},
		{"the schema again and again", "{__schema {types {" + numbered(100, "n%d: fields {name type {name}} ") + "}}}", house, 4,
			ErrMuch},
		{"as many fields as may be", "{" + numbered(1000, "n%d: __typename ") + "}", house, 4, nil},
		{"one field more", "{" + numbered(1001, "n%d: __typename ") + "}", house, 4, ErrMuch},
		{"the same field again and again", "{rooms {" + strings.Repeat("name ", 1000) + "}}", house, 4, ErrMuch},
		{"fragments that double", `{rooms {...F0}} ` + func() (all string) {
			for i := range 12 {
				all += fmt.Sprintf("fragment F%d on Room {...F%d ...F%d} ", i, i+1, i+1)
			}
			return all + "fragment F12 on Room {name}"
		}(), house, 4, ErrMuch},
		{"as many definitions as may be", chain(16), house, 4, nil},
		{"one more", chain(17), house, 4, ErrMuch},
		{"many operations", numbered(200, "query q%d {...F}") + "fragment F on Query {broken}", house, 4, ErrMuch},
		{"as many visits as may be", `{rooms {name}}`, house, 30_000, nil},
		{"more", `{rooms {name}}`, house, 30_001, ErrMuch},
		{"as large an answer as may be", `{rooms {note}}`, house, 2000, nil},
		{"a larger one", `{rooms {note}}`, house, 2100, ErrMuch},
		{"an answer of one's own", `{rooms {note}}`, small, 2, nil},
		{"and larger", `{rooms {note}}`, small, 3, ErrMuch},
	} {
		data, err := c.of.Ask(t.Context(), of(c.rooms), c.question, "", nil)
		if !errors.Is(err, c.want) || (data == nil) != (c.want != nil) {
			t.Errorf("%s: %d bytes and %v, want %v", c.name, len(data), err, c.want)
		}
	}
}

// The library looks at a question again for each of its definitions, before any other limit counts.
func TestDefinitionsAreCounted(t *testing.T) {
	many := strings.Repeat("{x}", 40)
	for _, c := range []struct {
		name, question string
		want           int
	}{
		{"none", "", 0},
		{"of every sort", "{a} query b {c {d}} mutation {e} subscription {f} fragment g on H {i}", 5},
		{"side by side", many, 40},
		{"objects of a default", `query($a: T = {b: {c: 1}}, $d: [T] = [{b: 1} {b: 2}]) @e(f: {g: 1}) {h}`, 1},
		{"objects of an argument", `{a(b: {c: {d: 1}}) @e(f: {g: 1}) {h}}`, 1},
		{"braces in a text", `{a(b: "}{ \"}{ \\") {c}} {d}`, 2},
		{"braces with escapes", `{a(b: "\u{41}\u{0001F600}") {c}} {d}`, 2},
		{"braces in a comment", "{a #}{}{ \"\n} #\r{b}", 2},
		{"braces in a block of text", `{a(b: """}{ " "" \""" }{""") {c}} {d}`, 2},
		{"after an empty block", `"""""" query a {b} """""" query c {d}`, 2},
		{"after a block that ends in a backslash", `"""\\""" """ query a {b} {c}`, 2},
		{"between blocks", `""" """` + many + `""" """`, 40},
		{"after a text that opens a block", `"a"""" """` + many + `""" """`, 40},
		{"after a text that opens a block over lines", "\"a\"\"\n\"\"\"" + many, 40},
		{"after a text with a carriage return", "\"\r\"\"\"\"\"" + many, 40},
		{"between blocks with a quote in each", `""" " """` + many + `""" " """`, 40},
		{"after a comment with quotes", "#\"\"\"\n" + many, 40},
	} {
		if got := definitions(c.question); got != c.want {
			t.Errorf("%s: %d definitions, want %d", c.name, got, c.want)
		}
	}
}

// What the library would check for long is refused before it begins, and a large question of a usual form is not.
func TestDear(t *testing.T) {
	uses := func(n int) string { return "{" + strings.Repeat("a(k: $k) ", n) + "}" }
	// n operations, each with the variable, that share a fragment
	several := func(n int, of string, used int) (all string) {
		for i := range n {
			all += fmt.Sprintf("query q%d($k: %s) {...F} ", i, of)
		}
		return all + "fragment F on Query " + uses(used)
	}
	many := func(n int) map[string]any { return map[string]any{"k": slices.Repeat([]any{"card1"}, n)} }
	for _, c := range []struct {
		name, question string
		variables      map[string]any
		want           bool
	}{
		{"thousands of values", "query ($k: [String!]) " + uses(3), many(5000), false},
		{"many uses of a variable", "query ($k: [String!]) " + uses(990), nil, false},
		{"more of them", "query ($k: [String!]) " + uses(1000), nil, true},
		{"many uses in several operations", several(9, "Int", 80), nil, false},
		{"more there", several(9, "Int", 120), nil, true},
		{"lists within lists, in several", several(9, strings.Repeat("[", 120)+"Int"+strings.Repeat("]", 120), 1), nil, true},
		{"many spreads", strings.Repeat("{...F}", 9) + "fragment F on Query {" + strings.Repeat("...F ", 120) + "}", nil, true},
		{"many uses of many values", "query ($k: [String!]) " + uses(200), many(200), true},
		{"of values within values", "query ($k: [String!]) " + uses(200),
			map[string]any{"k": []any{map[string]any{"in": many(200)["k"]}}}, true},
		{"many spreads of many texts", "{" + strings.Repeat("...F ", 200) + "} fragment F on Query {a(k: [" +
			strings.Repeat(`"" `, 200) + "])}", nil, true},
		{"a long name", "query " + strings.Repeat("q", 255) + "{a}", nil, false},
		{"a longer one", "query " + strings.Repeat("q", 256) + "{a}", nil, true},
		{"a long text", `{a(k: "` + strings.Repeat("$k ... [", 2000) + `")}`, nil, false},
	} {
		if got := dear(c.question, c.variables); got != c.want {
			t.Errorf("%s: %t, want %t", c.name, got, c.want)
		}
	}
}

// However a question is written, the library finds no more definitions in it than are counted. It names each operation without a
// name beside another, and each fragment that nothing uses.
func FuzzDefinitions(f *testing.F) {
	for _, text := range []string{"{a} {b}", `"a"""" {x} """ """ {y} {z}`, "\"a\"\"\n\"\"\" {x} {y}",
		"\"\"\"\\\"\"\"\"\"\" {x} {y}",
		`query($a: T = {b: "}{"}) {c} fragment F on T {d}`, "#\"\"\"\n{a} #{\r{b}",
		`"\u{41}\"" query {a} {b(c: "\uD83D\uDE00}{")}`,
		`"" "" {x} {y}`, "\ufeff{a} {b}", "\"\r\"\"\"\"\"{a}{b}"} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 500 {
			return
		}
		n := definitions(text)
		defer func() { _ = recover() }() // of a text that it cannot read
		found := 0
		for _, e := range house.exec(asking(t, text), text, "", nil).Errors {
			if e.Rule == "LoneAnonymousOperationRule" || e.Rule == "NoUnusedFragmentsRule" {
				found++
			}
		}
		if n < found {
			t.Errorf("%q has %d definitions, and %d are counted", text, found, n)
		}
	})
}

// Other names and long ones make a visit count for more.
func TestVisitsAreCounted(t *testing.T) {
	for _, c := range []struct {
		name, question string
		want           int64
	}{
		{"none", `{__typename}`, 0},
		{"what a resolver counts", `{rooms {name}}`, 4},
		{"what each leads to", `{rooms {next {name}}}`, 8},
		{"as many names as are free", `{rooms {` + numbered(15, "a%d:name ") + `}}`, 4},
		{"one more", `{rooms {` + numbered(16, "a%d:name ") + `}}`, 8},
		{"colons in texts", `{rooms(names: [` + strings.Repeat(`"q:a\":" `, 40) + `]) {name}}`, 44},
		{"names after a comment", "{rooms { #\"\n" + numbered(16, "a%d:name ") + `}}`, 8},
		{"colons in a comment", "{rooms { # " + strings.Repeat("a:b ", 40) + "\nname}}", 4},
		{"names beside a block of text", `{n: room(name: """ " """) {name} rooms {` + numbered(15, "a%d:name ") +
			`} room(name: """ " """) {name}}`, 8},
		{"a name as long as is free", `{rooms {` + strings.Repeat("a", 20+63) + `:name}}`, 4},
		{"a longer one", `{rooms {` + strings.Repeat("a", 20+64) + `:name}}`, 8},
		{"one in other letters", `{rooms {` + strings.Repeat("\u00e9", (20+64)/2) + `:name}}`, 8},
	} {
		ctx := asking(t, c.question)
		if a := house.exec(ctx, c.question, "", nil); len(a.Errors) > 0 {
			t.Fatal(c.name, a.Errors)
		}
		if got := ctx.Value(asked{}).(question).budget.Visited(); got != c.want {
			t.Errorf("%s counts %d visits, want %d", c.name, got, c.want)
		}
	}
}

// While one field is made no other is, so a question takes one processor at most, however many it could have.
func TestAQuestionIsWalkedByOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(houseSchema, &root{}, 2<<20)
		var meanwhile int64
		about := func(b *Budget) any {
			q := of(4)(b).(*rooms)
			q.slow = func() {
				before := b.left.Load()
				synctest.Wait() // until nothing goes on but what waits for this
				meanwhile = before - b.left.Load()
			}
			return q
		}
		if _, err := s.Ask(t.Context(), about, "{slow "+numbered(300, "n%d: rooms {name} ")+"}", "", nil); err != nil {
			t.Fatal(err)
		}
		if meanwhile != 0 {
			t.Errorf("%d visits were made while one field was", meanwhile)
		}
	})
}

func TestMistakes(t *testing.T) {
	for _, c := range []struct {
		name, question, operation string
		says                      string // of the first
		told                      int
	}{
		{"no GraphQL", "{", "", "syntax error", 1},
		{"an escape that is none", `"\70000000" {rooms {name}}`, "", "cannot be read", 1},
		{"no such field", "{rooms {token}}", "", `Cannot query field "token"`, 1},
		{"a change", `mutation {rooms {name}}`, "", "no mutations are offered by the schema", 1},
		{"a subscription", `subscription {rooms {name}}`, "", "no subscriptions are offered by the schema", 1},
		{"many mistakes", "{rooms {" + numbered(30, " x%d") + "}}", "", `Cannot query field "x0"`, 10},
		{"a variable that is not given", `query($n: String!) {room(name: $n) {name}}`, "", "n", 1},
		{"which of two", `query a {__typename} query b {__typename}`, "", "more than one operation", 1},
		{"none of the two", `query a {__typename} query b {__typename}`, "c", "no operation", 1},
	} {
		data, err := house.Ask(t.Context(), of(4), c.question, c.operation, nil)
		told, _ := errors.AsType[Mistakes](err)
		if data != nil || len(told) != c.told || !strings.Contains(told[0].Message, c.says) {
			t.Errorf("%s: %s, %v %+v", c.name, data, err, told)
		}
	}
	_, err := house.Ask(t.Context(), of(4), "{\n  rooms {token}}", "", nil)
	if told, _ := errors.AsType[Mistakes](err); len(told) != 1 || !slices.Equal(told[0].Locations, []Location{{2, 10}}) {
		t.Errorf("a mistake is at %+v", told)
	}
	data, err := house.Ask(t.Context(), of(4), `query a($n: String!) {room(name: $n) {name}} query b {__typename}`, "a",
		map[string]any{"n": "r1"})
	if string(data) != `{"room":{"name":"r1"}}` || err != nil {
		t.Errorf("one of two with a variable: %s %v", data, err)
	}
}

func TestAFault(t *testing.T) {
	data, err := house.Ask(t.Context(), of(4), "{broken}", "", nil)
	if f, is := errors.AsType[Fault](err); data != nil || !is || f.Of != "a fault" {
		t.Errorf("%s, %v", data, err)
	}
}

func TestAQuestionEndsWithItsClient(t *testing.T) {
	ctx, leave := context.WithCancel(t.Context())
	leave()
	if data, err := house.Ask(ctx, of(4), "{rooms {name}}", "", nil); data != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("%s %v", data, err)
	}
}

// Whatever is asked, there is an answer or an error, and an answer is JSON.
func FuzzAsk(f *testing.F) {
	for _, text := range []string{"", "{", "{rooms {name next {note}}}", `{rooms {...F}} fragment F on Room {next {...F}}`,
		`query a($n: String = "r1", $k: [String!]) {room(name: $n) @include(if: true) {name} rooms(names: $k) {name}}`,
		`mutation {x}`, `{a: rooms {b: name}}`, `"""text""" query {rooms {name}}`, `"\70000000"`, `{broken}`} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		data, err := house.Ask(t.Context(), of(4), text, "", map[string]any{"n": "r0", "k": []any{"r2"}})
		if (data == nil) == (err == nil) || data != nil && !json.Valid(data) {
			t.Errorf("%q is answered with %s, %v", text, data, err)
		}
		_, told := errors.AsType[Mistakes](err)
		_, fault := errors.AsType[Fault](err)
		if err != nil && !told && !fault && !errors.Is(err, ErrDeep) && !errors.Is(err, ErrMuch) {
			t.Errorf("%q: %v", text, err)
		}
	})
}
