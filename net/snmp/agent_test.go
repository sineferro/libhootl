// SPDX-License-Identifier: BSD-3-Clause

package snmp

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// table is a View of rows in order. It records what is asked of it.
type table struct {
	rows []Binding

	views, commits int
	checked        []Binding
	refuse, fail   error
}

func (t *table) view() View { t.views++; return t }

func (t *table) Get(o OID) Value {
	for _, row := range t.rows {
		if row.OID.Compare(o) == 0 {
			return row.Value
		}
	}
	return NoSuchInstance
}

func (t *table) Next(after OID) (Binding, bool) {
	for _, row := range t.rows {
		if row.OID.Compare(after) > 0 {
			return row, true
		}
	}
	return Binding{}, false
}

func (t *table) Check(b []Binding) (func() error, error) {
	t.checked = b
	if t.refuse != nil {
		return nil, t.refuse
	}
	return func() error { t.commits++; return t.fail }, nil
}

func threeRows() *table {
	return &table{rows: []Binding{
		set(OID{1, 3, 1}, Text("strip")), set(OID{1, 3, 2, 1}, Integer(1)), set(OID{1, 3, 2, 2}, Integer(2)),
	}}
}

func agent(t testing.TB, view func() View, most int) *Agent {
	t.Helper()
	a, err := New(Config{View: view, Communities: []Community{{Name: "public"}, {Name: "private", Write: true}}, MaxAnswer: most})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// ask sends a request and returns the response, or nil if there is no answer.
func ask(t *testing.T, a *Agent, community string, request pdu) *pdu {
	t.Helper()
	request.requestID = 77
	b, err := encode(community, request)
	if err != nil {
		t.Fatal(err)
	}
	answer := a.Answer(b)
	if answer == nil {
		return nil
	}
	c, p, err := decodeMessage(answer)
	if err != nil || string(c) != community || p.kind != pduResponse || p.requestID != 77 || len(answer) > a.maxAnswer {
		t.Fatalf("answer of %d bytes %q, %+v, %v", len(answer), c, p, err)
	}
	return &p
}

func wantAnswer(t *testing.T, got *pdu, status Status, index int, bindings []Binding) {
	t.Helper()
	if got == nil {
		t.Fatal("no answer")
	}
	if got.status != int32(status) || got.index != int32(index) || !reflect.DeepEqual(got.bindings, bindings) {
		t.Errorf("status %d at %d with %v, want %d at %d with %v", got.status, got.index, got.bindings, status, index, bindings)
	}
}

func TestGet(t *testing.T) {
	v := threeRows()
	a := agent(t, v.view, 0)
	got := ask(t, a, "public", pdu{kind: pduGet, bindings: asks(OID{1, 3, 2, 2}, OID{1, 3, 9}, OID{1, 3, 1})})
	wantAnswer(t, got, 0, 0, []Binding{set(OID{1, 3, 2, 2}, Integer(2)), set(OID{1, 3, 9}, NoSuchInstance),
		set(OID{1, 3, 1}, Text("strip"))})
	if v.views != 1 {
		t.Errorf("%d views for one request", v.views)
	}
}

func TestNext(t *testing.T) {
	a := agent(t, threeRows().view, 0)
	got := ask(t, a, "public", pdu{kind: pduNext, bindings: asks(OID{1, 3}, OID{1, 3, 2, 1}, OID{1, 3, 2, 2})})
	wantAnswer(t, got, 0, 0, []Binding{set(OID{1, 3, 1}, Text("strip")), set(OID{1, 3, 2, 2}, Integer(2)),
		set(OID{1, 3, 2, 2}, EndOfView)})
}

// A walk over rows that come and go between its requests goes forward and ends.
func TestWalkOfAChangingTable(t *testing.T) {
	v := &table{}
	generation := uint32(0)
	a := agent(t, func() View {
		generation++
		v.rows = []Binding{set(OID{1, 3, 1}, Integer(0))}
		// Each time, the rows before are gone and one later row is there, for some requests.
		if generation < 10 {
			v.rows = append(v.rows, set(OID{1, 3, 2, generation}, Integer(1)))
		}
		v.rows = append(v.rows, set(OID{1, 3, 3}, Integer(2)))
		return v
	}, 0)
	var walked []string
	for at := (OID{1, 3}); len(walked) < 20; {
		got := ask(t, a, "public", pdu{kind: pduNext, bindings: asks(at)})
		if got.bindings[0].Value.Kind() == KindEndOfView {
			break
		}
		at = got.bindings[0].OID
		walked = append(walked, at.String())
	}
	if want := []string{"1.3.1", "1.3.2.2", "1.3.2.3", "1.3.2.4", "1.3.2.5", "1.3.2.6", "1.3.2.7", "1.3.2.8", "1.3.2.9",
		"1.3.3"}; !slices.Equal(walked, want) {
		t.Errorf("walked %v, want %v", walked, want)
	}
}

// back is a View whose Next does not go forward.
type back struct{ *table }

func (b back) Next(OID) (Binding, bool) { return set(OID{1, 3}, Integer(0)), true }

func TestViewAtFault(t *testing.T) {
	stuck := agent(t, func() View { return back{threeRows()} }, 0)
	unwritable := agent(t, (&table{rows: []Binding{set(OID{1, 3, 1}, ObjectID(nil))}}).view, 0)
	for _, c := range []struct {
		name  string
		agent *Agent
		ask   pdu
		index int
	}{
		{"next that stays", stuck, pdu{kind: pduNext, bindings: asks(OID{1, 2}, OID{1, 3})}, 2},
		{"bulk that stays", stuck, pdu{kind: pduBulk, index: 100, bindings: asks(OID{1, 2})}, 1},
		{"a value that cannot be written", unwritable, pdu{kind: pduGet, bindings: asks(OID{1, 3, 1})}, 1},
		{"the same in a bulk", unwritable, pdu{kind: pduBulk, status: 1, bindings: asks(OID{1, 3})}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			wantAnswer(t, ask(t, c.agent, "public", c.ask), statusGenErr, c.index, c.ask.bindings)
		})
	}
}

func TestBulk(t *testing.T) {
	a := agent(t, threeRows().view, 0)
	first, second, third := set(OID{1, 3, 1}, Text("strip")), set(OID{1, 3, 2, 1}, Integer(1)), set(OID{1, 3, 2, 2}, Integer(2))
	end := set(OID{1, 3, 2, 2}, EndOfView)
	for _, c := range []struct {
		name   string
		once   int32
		rounds int32
		asked  []OID
		want   []Binding
	}{
		{"one once and two of two", 1, 2, []OID{{1, 3}, {1, 3}, {1, 3, 2}},
			[]Binding{first, first, second, second, third}},
		{"rounds after the end", 0, math.MaxInt32, []OID{{1, 3, 2, 1}}, []Binding{third, end}},
		{"one of two at its end", 0, 2, []OID{{1, 3, 2, 2}, {1, 3}}, []Binding{end, first, end, second}},
		{"more once than asked", 9, 9, []OID{{1, 3}}, []Binding{first}},
		{"negative numbers", -1, -1, []OID{{1, 3}}, nil},
		{"no repetitions", 0, 0, []OID{{1, 3}}, nil},
		{"nothing asked", 0, math.MaxInt32, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ask(t, a, "public", pdu{kind: pduBulk, status: c.once, index: c.rounds, bindings: asks(c.asked...)})
			wantAnswer(t, got, 0, 0, c.want)
		})
	}
}

// wide is rows of texts, each binding of the same size.
func wide(rows, text int) *table {
	v := &table{}
	for i := range rows {
		v.rows = append(v.rows, set(OID{1, 3, uint32(i)}, Text(strings.Repeat("a", text))))
	}
	return v
}

// A bulk answer stops at the last binding that fits: to the byte.
func TestBulkIsCut(t *testing.T) {
	v := wide(100, 92) // 100 bytes for each binding
	request := pdu{kind: pduBulk, index: math.MaxInt32, bindings: asks(OID{1, 3})}
	e := exchange{envelope: communityEnvelope("public"), request: pdu{requestID: 77}}
	for _, c := range []struct{ most, bindings int }{
		{e.size(0, 0, 700), 7}, {e.size(0, 0, 700) - 1, 6}, {0, 14},
	} {
		got := ask(t, agent(t, v.view, c.most), "public", request)
		wantAnswer(t, got, 0, 0, v.rows[:c.bindings])
	}
}

// An answer without a binding would have a walk ask for the same again, without end. Where a later one does not fit, it is cut.
func TestBulkOfWhatDoesNotFit(t *testing.T) {
	long := wide(1, 600)
	for name, request := range map[string]pdu{
		"repeated": {kind: pduBulk, index: 10, bindings: asks(OID{1, 3})},
		"once":     {kind: pduBulk, status: 1, bindings: asks(OID{1, 3})},
	} {
		t.Run(name, func(t *testing.T) {
			wantAnswer(t, ask(t, agent(t, long.view, 484), "public", request), statusTooBig, 0, nil)
		})
	}
	later := &table{rows: []Binding{set(OID{1, 3, 1}, Integer(1)), set(OID{1, 3, 2}, Text(strings.Repeat("a", 600)))}}
	got := ask(t, agent(t, later.view, 484), "public", pdu{kind: pduBulk, index: 10, bindings: asks(OID{1, 3})})
	wantAnswer(t, got, 0, 0, later.rows[:1])
	a, _ := secureAgent(t, long.view, SHA256)
	c := login(t, a, SHA256, "operator")
	c.maxSize = 484
	_, secured := c.ask(pdu{kind: pduBulk, requestID: 77, index: 10, bindings: asks(OID{1, 3})})
	wantAnswer(t, &secured, statusTooBig, 0, nil)
}

func TestTooBig(t *testing.T) {
	v := wide(2, 600)
	a := agent(t, v.view, 0)
	both := asks(OID{1, 3, 0}, OID{1, 3, 1})
	wantAnswer(t, ask(t, a, "public", pdu{kind: pduGet, bindings: both}), 0, 0, v.rows)
	wantAnswer(t, ask(t, agent(t, v.view, 1000), "public", pdu{kind: pduGet, bindings: both}), statusTooBig, 0, nil)
	many := make([]OID, 129)
	for i := range many {
		many[i] = OID{1, 3}
	}
	wantAnswer(t, ask(t, a, "public", pdu{kind: pduGet, bindings: asks(many...)}), statusTooBig, 0, nil)
	// A SET whose answer could not be sent is not done.
	big := []Binding{set(OID{1, 3, 0}, Text(strings.Repeat("b", 600)))}
	wantAnswer(t, ask(t, agent(t, v.view, 484), "private", pdu{kind: pduSet, bindings: big}), statusTooBig, 0, nil)
	if v.checked != nil || v.commits != 0 {
		t.Errorf("checked %v and did %d", v.checked, v.commits)
	}
	// Where not even that fits, nothing is said.
	long, err := New(Config{View: v.view, Communities: []Community{{Name: strings.Repeat("c", 500)}}, MaxAnswer: 484})
	if err != nil {
		t.Fatal(err)
	}
	if got := ask(t, long, strings.Repeat("c", 500), pdu{kind: pduGet, bindings: both}); got != nil {
		t.Errorf("answered %+v", got)
	}
}

func TestSet(t *testing.T) {
	three := []Binding{set(OID{1, 3, 1}, Text(strings.Repeat("x", 1024))), set(OID{1, 3, 2}, Integer(2)), set(OID{1, 3, 3}, Null)}
	with := func(third Binding) []Binding { return []Binding{three[0], three[1], third} }
	for _, c := range []struct {
		name         string
		community    string
		bindings     []Binding
		refuse, fail error
		status       Status
		index        int
		checks       bool
		commits      int
	}{
		{name: "done", community: "private", bindings: three, checks: true, commits: 1},
		{name: "of nothing", community: "private", checks: true, commits: 1},
		{name: "a community that reads", community: "public", bindings: three, status: StatusNoAccess, index: 1},
		{name: "the third is refused", community: "private", bindings: three,
			refuse: fmt.Errorf("the outlet: %w", &SetError{Status: StatusWrongValue, Index: 2}),
			status: StatusWrongValue, index: 3, checks: true},
		{name: "another error", community: "private", bindings: three, refuse: errors.New("no"),
			status: statusGenErr, index: 1, checks: true},
		{name: "the commit fails", community: "private", bindings: three, fail: errors.New("no"),
			status: statusCommitFailed, checks: true, commits: 1},
		{name: "a name twice", community: "private", bindings: with(three[1]), status: StatusInconsistentValue, index: 3},
		{name: "a text too long", community: "private", bindings: with(set(OID{1, 3, 3}, Text(strings.Repeat("x", 1025)))),
			status: StatusWrongLength, index: 3},
		{name: "no value but an exception", community: "private", bindings: with(set(OID{1, 3, 3}, NoSuchObject)),
			status: StatusWrongType, index: 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := &table{refuse: c.refuse, fail: c.fail}
			got := ask(t, agent(t, v.view, 4096), c.community, pdu{kind: pduSet, bindings: c.bindings})
			wantAnswer(t, got, c.status, c.index, c.bindings)
			if checked := v.views == 1; checked != c.checks || v.commits != c.commits {
				t.Errorf("checked %t and did %d, want %t and %d", checked, v.commits, c.checks, c.commits)
			}
			if c.checks && !reflect.DeepEqual(v.checked, c.bindings) {
				t.Errorf("checked %v", v.checked)
			}
		})
	}
}

// What is not a request of a community of the agent gets no answer, and the View is not asked for.
func TestSilence(t *testing.T) {
	v := threeRows()
	a := agent(t, v.view, 0)
	get, err := encode("public", pdu{kind: pduGet, bindings: asks(OID{1, 3, 1})})
	if err != nil {
		t.Fatal(err)
	}
	unknown, _ := encode("Public", pdu{kind: pduGet, bindings: asks(OID{1, 3, 1})})
	response, _ := encode("public", pdu{kind: pduResponse})
	many := make([]OID, 129)
	for i := range many {
		many[i] = OID{1, 3}
	}
	unknownAndMany, _ := encode("nobody", pdu{kind: pduGet, bindings: asks(many...)})
	long, _ := encode("public", pdu{kind: pduGet, bindings: []Binding{set(OID{1, 3}, Text(strings.Repeat("a", 8192)))}})
	for name, b := range map[string][]byte{
		"an unknown community": unknown, "with too many bindings": unknownAndMany, "a response": response,
		"over 8192 bytes": long, "cut": get[:len(get)-1], "version 1": fromHex("3006 020100 0400"), "nothing": nil,
	} {
		if got := a.Answer(b); got != nil {
			t.Errorf("%s: answered %x", name, got)
		}
	}
	if v.views != 0 || a.Answer(get) == nil {
		t.Errorf("%d views, and the request as it should be got no answer or was the first", v.views)
	}
}

func TestNew(t *testing.T) {
	view := threeRows().view
	one := []Community{{Name: "s3cret"}}
	for name, c := range map[string]Config{
		"no view":             {Communities: one},
		"nobody to ask":       {View: view},
		"an empty community":  {View: view, Communities: []Community{{}}},
		"a community twice":   {View: view, Communities: []Community{one[0], {Name: "s3cret", Write: true}}},
		"an answer too small": {View: view, Communities: one, MaxAnswer: 483},
		"an answer too large": {View: view, Communities: one, MaxAnswer: 65508},
	} {
		if a, err := New(c); err == nil || a != nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: %v, %v", name, a, err)
		}
	}
	for most, want := range map[int]int{0: 1472, 484: 484, 65507: 65507} {
		if a, err := New(Config{View: view, Communities: one, MaxAnswer: most}); err != nil || a.maxAnswer != want {
			t.Errorf("MaxAnswer %d: %+v, %v", most, a, err)
		}
	}
}

// Whatever arrives, the answer is nil or a response within the limit that can be read.
func FuzzAnswer(f *testing.F) {
	for _, c := range messages {
		f.Add(fromHex(c.wire))
	}
	for _, c := range broken {
		f.Add(c.wire)
	}
	for _, p := range []pdu{
		{kind: pduGet, bindings: asks(OID{1, 3, 1}, OID{1, 3, 9})},
		{kind: pduNext, bindings: asks(OID{1, 3})},
		{kind: pduBulk, status: 1, index: math.MaxInt32, bindings: asks(OID{1, 3}, OID{1, 3, 2})},
		{kind: pduSet, bindings: []Binding{set(OID{1, 3, 1}, Text("on")), set(OID{1, 3, 1}, Integer(0))}},
	} {
		b, err := encode("private", p)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	a := agent(f, wide(40, 20).view, 484)
	f.Fuzz(func(t *testing.T, b []byte) {
		answer := a.Answer(b)
		if answer == nil {
			return
		}
		if _, p, err := decodeMessage(answer); err != nil || p.kind != pduResponse || len(answer) > 484 {
			t.Errorf("%x answered with %d bytes %x: %v", b, len(answer), answer, err)
		}
	})
}
