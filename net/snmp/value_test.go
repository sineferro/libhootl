// SPDX-License-Identifier: BSD-3-Clause

package snmp

import (
	"math"
	"reflect"
	"testing"
)

// Each value gives what it was made of, and zero for what it is not.
func TestValue(t *testing.T) {
	type all struct {
		kind    Kind
		number  int32
		count   uint64
		text    string
		oid     OID
		address [4]byte
	}
	for _, c := range []struct {
		value Value
		want  all
	}{
		{Value{}, all{kind: KindNull}},
		{Integer(-5), all{kind: KindInteger, number: -5}},
		{Text("on"), all{kind: KindText, text: "on"}},
		{ObjectID(OID{1, 3}), all{kind: KindObjectID, oid: OID{1, 3}}},
		{Address([4]byte{127, 0, 0, 1}), all{kind: KindAddress, address: [4]byte{127, 0, 0, 1}}},
		{Counter(math.MaxUint32), all{kind: KindCounter, count: math.MaxUint32}},
		{Gauge(7), all{kind: KindGauge, count: 7}},
		{Ticks(100), all{kind: KindTicks, count: 100}},
		{Counter64(math.MaxUint64), all{kind: KindCounter64, count: math.MaxUint64}},
		{EndOfView, all{kind: KindEndOfView}},
	} {
		v := c.value
		got := all{v.Kind(), v.Int(), v.Uint(), v.Text(), v.ObjectID(), v.Address()}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v gives %+v, want %+v", v, got, c.want)
		}
	}
}
