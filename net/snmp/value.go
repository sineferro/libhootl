// SPDX-License-Identifier: BSD-3-Clause

package snmp

// Kind is the type of a Value.
type Kind uint8

// The kinds. The last three are not values, but say why there is none.
const (
	KindNull Kind = iota
	KindInteger
	KindText
	KindObjectID
	KindAddress
	KindCounter
	KindGauge
	KindTicks
	KindCounter64
	KindNoSuchObject
	KindNoSuchInstance
	KindEndOfView
)

// Value is the value of one instance. The zero Value is Null. The method for another kind than its own returns zero.
type Value struct {
	kind Kind
	n    uint64
	s    string
	oid  OID
}

var (
	// Null is the value of the bindings of a request that asks.
	Null = Value{}
	// NoSuchObject says that the agent has no object of this name.
	NoSuchObject = Value{kind: KindNoSuchObject}
	// NoSuchInstance says that the object is there, but not this instance of it.
	NoSuchInstance = Value{kind: KindNoSuchInstance}
	// EndOfView says that nothing comes after this name.
	EndOfView = Value{kind: KindEndOfView}
)

// Integer is an INTEGER or Integer32.
func Integer(n int32) Value { return Value{kind: KindInteger, n: uint64(n)} }

// Text is an OCTET STRING. It may hold any bytes.
func Text(s string) Value { return Value{kind: KindText, s: s} }

// ObjectID is an OBJECT IDENTIFIER. It is written only if o has two parts at least, the first 0, 1 or 2, and the second below 40
// after 0 or 1.
func ObjectID(o OID) Value { return Value{kind: KindObjectID, oid: o} }

// Address is an IpAddress, which holds version 4 only.
func Address(a [4]byte) Value { return Value{kind: KindAddress, s: string(a[:])} }

// Counter is a Counter32, which only goes up and starts again at zero.
func Counter(n uint32) Value { return Value{kind: KindCounter, n: uint64(n)} }

// Gauge is a Gauge32 or Unsigned32.
func Gauge(n uint32) Value { return Value{kind: KindGauge, n: uint64(n)} }

// Ticks is a TimeTicks, in hundredths of a second.
func Ticks(n uint32) Value { return Value{kind: KindTicks, n: uint64(n)} }

// Counter64 is a Counter64.
func Counter64(n uint64) Value { return Value{kind: KindCounter64, n: n} }

// Kind returns the type of the value.
func (v Value) Kind() Kind { return v.kind }

// Int returns the number of an Integer.
func (v Value) Int() int32 {
	if v.kind != KindInteger {
		return 0
	}
	return int32(v.n)
}

// Uint returns the number of a Counter, Gauge, Ticks or Counter64.
func (v Value) Uint() uint64 {
	if v.kind < KindCounter || v.kind > KindCounter64 {
		return 0
	}
	return v.n
}

// Text returns the bytes of a Text.
func (v Value) Text() string {
	if v.kind != KindText {
		return ""
	}
	return v.s
}

// ObjectID returns the name of an ObjectID.
func (v Value) ObjectID() OID { return v.oid }

// Address returns the address of an Address.
func (v Value) Address() [4]byte {
	var a [4]byte
	if v.kind == KindAddress {
		copy(a[:], v.s)
	}
	return a
}

// Binding is the name of an instance with its value.
type Binding struct {
	OID   OID
	Value Value
}
