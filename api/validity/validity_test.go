// SPDX-License-Identifier: BSD-3-Clause

package validity

import (
	"reflect"
	"testing"
)

func want(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) { // which tells nil from empty
		t.Errorf("%s: %#v, want %#v", what, got, want)
	}
}

func TestReasons(t *testing.T) {
	for _, c := range []struct {
		name             string
		do               func(r *Reasons) []string
		gave, now, ended []string
	}{
		{"nothing", func(r *Reasons) []string { return append(r.End(9, "late"), r.EndAll(9)...) }, nil, nil, nil},
		{"raised", func(r *Reasons) []string { r.Raise(3, "refused", "late"); r.Raise(4, "missed"); return nil },
			nil, []string{"late", "missed", "refused"}, nil},
		{"ended by who saw the event", func(r *Reasons) []string {
			r.Raise(3, "refused", "late")
			return r.End(3, "refused", "late")
		}, []string{"late", "refused"}, nil, []string{"late", "refused"}},
		{"kept from who did not", func(r *Reasons) []string { r.Raise(3, "late"); return r.End(2, "late") },
			nil, []string{"late"}, nil},
		{"raised again while it holds", func(r *Reasons) []string {
			r.Raise(3, "late")
			r.Raise(5, "late")
			return r.End(4, "late")
		}, nil, []string{"late"}, nil},
		{"raised by an older event too", func(r *Reasons) []string {
			r.Raise(5, "late")
			r.Raise(3, "late")
			return r.End(4, "late")
		}, nil, []string{"late"}, nil},
		{"raised again after its end", func(r *Reasons) []string {
			r.Raise(3, "late")
			r.EndAll(3)
			r.Raise(5, "late")
			return r.End(4, "late")
		}, nil, []string{"late"}, []string{"late"}},
		{"only those named", func(r *Reasons) []string {
			r.Raise(3, "refused", "late")
			return r.End(3, "late", "missed", "late")
		}, []string{"late"}, []string{"refused"}, []string{"late"}},
		{"none named", func(r *Reasons) []string { r.Raise(3, "late"); return r.End(3) }, nil, []string{"late"}, nil},
		{"all that were seen", func(r *Reasons) []string {
			r.Raise(3, "refused", "late")
			r.Raise(4, "missed")
			return r.EndAll(3)
		}, []string{"late", "refused"}, []string{"missed"}, []string{"late", "refused"}},
		{"ended in an earlier run", func(r *Reasons) []string {
			r.AddEnded("refused", "late")
			r.AddEnded("late")
			return r.EndAll(9)
		}, nil, nil, []string{"late", "refused"}},
		{"ended earlier, and holds", func(r *Reasons) []string { r.Raise(3, "late"); r.AddEnded("late"); return nil },
			nil, []string{"late"}, []string{"late"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var r Reasons
			want(t, "given", c.do(&r), c.gave)
			want(t, "now", r.Now(), c.now)
			want(t, "ended", r.Ended(), c.ended)
		})
	}
}
