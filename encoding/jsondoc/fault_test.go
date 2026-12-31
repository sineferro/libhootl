// SPDX-License-Identifier: BSD-3-Clause

package jsondoc_test

import (
	"strings"
	"testing"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

// faultCases are bodies and the fault each holds, by FaultOf's one rule: a body that decodes once a single allowance
// is made has that fault, and one that needs both, or none, or is no JSON, has none.
var faultCases = []struct {
	name  string
	body  string
	fault jsondoc.Fault
	ok    bool
}{
	{"a name given twice", `{"Name":"a","Name":"b"}`, jsondoc.DuplicateName, true},
	{"a name given twice below", `{"Inner":{"ID":"a","ID":"b"},"L":[1]}`, jsondoc.DuplicateName, true},
	{"a name given twice in an array's object", `{"L":[{"K":1,"K":1}]}`, jsondoc.DuplicateName, true},
	{"a byte that is not UTF-8", "{\"Name\":\"a\xffb\"}", jsondoc.InvalidText, true},
	{"a lone surrogate escape", `{"Name":"a\ud800b"}`, jsondoc.InvalidText, true},
	{"a lone low surrogate escape", `{"Name":"\udc00"}`, jsondoc.InvalidText, true},
	{"a name that is not UTF-8", "{\"N\xff\":1}", jsondoc.InvalidText, true},
	{"a strict body", `{"Name":"a","Inner":{"ID":"b"},"T":"\ud83d\ude00"}`, "", false},
	{"names that differ by case", `{"Name":"a","name":"b"}`, "", false},
	{"both faults", "{\"Name\":\"\xff\",\"Name\":1}", "", false},
	{"both faults, the repeat first", "{\"A\":1,\"A\":2,\"B\":\"\xff\"}", "", false},
	{"a truncated body", `{"Name":"a","Name":`, "", false},
	{"a truncated body with bad text", "{\"Name\":\"\xff", "", false},
	{"more after the value", `{"Name":"a","Name":"b"} {}`, "", false},
	{"no JSON", `<html><body>502</body></html>`, "", false},
	{"nothing", ``, "", false},
}

func TestFaultOf(t *testing.T) {
	for _, c := range faultCases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := jsondoc.FaultOf([]byte(c.body), len(c.body))
			if got != c.fault || ok != c.ok {
				t.Errorf("FaultOf = %q, %v; want %q, %v", got, ok, c.fault, c.ok)
			}
		})
	}
	t.Run("a body over the bound has none, one of exactly the bound has its fault", func(t *testing.T) {
		body := `{"Name":"` + strings.Repeat("a", 40) + `","Name":"b"}`
		if got, ok := jsondoc.FaultOf([]byte(body), len(body)); got != jsondoc.DuplicateName || !ok {
			t.Errorf("at the bound: %q, %v; want duplicate-name", got, ok)
		}
		if got, ok := jsondoc.FaultOf([]byte(body), len(body)-1); ok {
			t.Errorf("over the bound: %q, %v; want none", got, ok)
		}
	})
}

// A body has a fault only if Decode refuses it, so the fault is never one of a body that Decode takes.
func FuzzFaultOf(f *testing.F) {
	for _, c := range faultCases {
		f.Add([]byte(c.body))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		fault, ok := jsondoc.FaultOf(body, 1<<12)
		if !ok {
			if fault != "" {
				t.Fatalf("no fault, yet %q", fault)
			}
			return
		}
		var v any
		if jsondoc.Decode(body, &v) == nil {
			t.Fatalf("fault %q of a body that Decode takes", fault)
		}
		if fault != jsondoc.DuplicateName && fault != jsondoc.InvalidText {
			t.Fatalf("fault %q is no word of the vocabulary", fault)
		}
		if len(body) > 1<<12 {
			t.Fatal("a fault of a body over the bound")
		}
	})
}
