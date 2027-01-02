// SPDX-License-Identifier: BSD-3-Clause

package snmp

import (
	"errors"
	"fmt"
)

var (
	// errUnserved means that the message may be right, but is of a version or a kind that is not served.
	errUnserved = errors.New("snmp: not served")
	// errTooMany means that a message has more bindings than maxBindings.
	errTooMany = errors.New("snmp: too many bindings")
)

const (
	version2c = 1
	// maxBindings is the most bindings of a request that is read. A response has as many as its datagram holds.
	maxBindings = 128
)

// The kinds of PDU (RFC 3416, section 3) that are read: four requests, the response and the report.
const (
	pduGet      = 0xa0
	pduNext     = 0xa1
	pduResponse = 0xa2
	pduSet      = 0xa3
	pduBulk     = 0xa5
	// pduReport is the kind of a PDU that says why a message of version 3 was not served.
	pduReport = 0xa8
)

// pdu is what a message asks or answers. It is apart from the message, whose form differs between the versions.
type pdu struct {
	kind      byte
	requestID int32
	// status and index are the error of a response. In a bulk request they are the non-repeaters and the most repetitions.
	status, index int32
	bindings      []Binding
}

// decodeMessage reads a message of version 2c: its community and its PDU. The community shares memory with b. With
// errTooMany the PDU has all but its bindings, so that it can be answered.
func decodeMessage(b []byte) (community []byte, p pdu, err error) {
	outer := reader{b: b}
	message := reader{b: outer.element(tagSequence)}
	outer.end()
	version := message.integer()
	if err := errors.Join(outer.err, message.err); err != nil {
		return nil, pdu{}, err
	}
	if version != version2c {
		return nil, pdu{}, fmt.Errorf("%w: version", errUnserved)
	}
	community = message.element(tagText)
	kind, content := message.next()
	message.end()
	if message.err != nil {
		return nil, pdu{}, message.err
	}
	p, err = decodePDU(kind, content)
	return community, p, err
}

func decodePDU(kind byte, content []byte) (pdu, error) {
	switch kind {
	case pduGet, pduNext, pduResponse, pduSet, pduBulk, pduReport:
	default:
		return pdu{}, fmt.Errorf("%w: PDU", errUnserved)
	}
	r := reader{b: content}
	p := pdu{kind: kind, requestID: r.integer(), status: r.integer(), index: r.integer()}
	list := reader{b: r.element(tagSequence)}
	r.end()
	if r.err != nil {
		return pdu{}, r.err
	}
	for len(list.b) != 0 {
		if len(p.bindings) == maxBindings && kind != pduResponse {
			p.bindings = nil
			return p, errTooMany
		}
		binding, err := decodeBinding(&list)
		if err != nil {
			return pdu{}, err
		}
		p.bindings = append(p.bindings, binding)
	}
	return p, list.err
}

func decodeBinding(list *reader) (Binding, error) {
	r := reader{b: list.element(tagSequence)}
	name := r.element(tagObjectID)
	tag, content := r.next()
	r.end()
	if err := errors.Join(list.err, r.err); err != nil {
		return Binding{}, err
	}
	oid, err := decodeOID(name)
	if err != nil {
		return Binding{}, err
	}
	v, err := decodeValue(tag, content)
	return Binding{OID: oid, Value: v}, err
}

func decodeValue(tag byte, b []byte) (Value, error) {
	number := func(size int, kind Kind) (Value, error) {
		n, err := unsigned(b, size)
		return Value{kind: kind, n: n}, err
	}
	empty := func(v Value) (Value, error) {
		if len(b) != 0 {
			return Value{}, malformed("content in a value that has none")
		}
		return v, nil
	}
	switch tag {
	case tagInteger:
		n, err := signed(b)
		return Integer(n), err
	case tagText:
		return Text(string(b)), nil
	case tagNull:
		return empty(Null)
	case tagObjectID:
		o, err := decodeOID(b)
		return ObjectID(o), err
	case tagAddress:
		if len(b) != 4 {
			return Value{}, malformed("length of an address")
		}
		return Address([4]byte(b)), nil
	case tagCounter:
		return number(4, KindCounter)
	case tagGauge:
		return number(4, KindGauge)
	case tagTicks:
		return number(4, KindTicks)
	case tagCounter64:
		return number(8, KindCounter64)
	case tagNoSuchObject:
		return empty(NoSuchObject)
	case tagNoSuchInstance:
		return empty(NoSuchInstance)
	case tagEndOfView:
		return empty(EndOfView)
	}
	return Value{}, malformed("type of a value")
}

// appendBinding writes one binding. It returns ErrValue if a name in it cannot be written.
func appendBinding(b []byte, binding Binding) ([]byte, error) {
	content, err := appendOID(nil, binding.OID)
	if err != nil {
		return nil, err
	}
	switch v := binding.Value; v.kind {
	case KindNull:
		content = append(content, tagNull, 0)
	case KindInteger:
		content = appendInteger(content, v.Int())
	case KindText:
		content = appendElement(content, tagText, []byte(v.s))
	case KindObjectID:
		if content, err = appendOID(content, v.oid); err != nil {
			return nil, err
		}
	case KindAddress:
		content = appendElement(content, tagAddress, []byte(v.s))
	case KindCounter:
		content = appendUnsigned(content, tagCounter, v.n)
	case KindGauge:
		content = appendUnsigned(content, tagGauge, v.n)
	case KindTicks:
		content = appendUnsigned(content, tagTicks, v.n)
	case KindCounter64:
		content = appendUnsigned(content, tagCounter64, v.n)
	case KindNoSuchObject:
		content = append(content, tagNoSuchObject, 0)
	case KindNoSuchInstance:
		content = append(content, tagNoSuchInstance, 0)
	case KindEndOfView:
		content = append(content, tagEndOfView, 0)
	default:
		return nil, ErrValue
	}
	return appendElement(b, tagSequence, content), nil
}

// encodePDU writes the element of a PDU. The list is the bindings as appendBinding wrote them, one after the other, and those
// of p are not looked at.
func encodePDU(p pdu, list []byte) []byte {
	content := appendInteger(nil, p.requestID)
	content = appendInteger(content, p.status)
	content = appendInteger(content, p.index)
	content = appendElement(content, tagSequence, list)
	return appendElement(nil, p.kind, content)
}

// pduSize is the bytes of that element if the list has n.
func pduSize(p pdu, n int) int {
	var scratch [8]byte
	return elementSize(len(appendInteger(scratch[:0], p.requestID)) + len(appendInteger(scratch[:0], p.status)) +
		len(appendInteger(scratch[:0], p.index)) + elementSize(n))
}

// envelope is what a message has around its PDU, which differs between the versions.
type envelope interface {
	// size is the bytes of the message whose PDU element has n.
	size(n int) int
	wrap(pduElement []byte) []byte
}

// communityEnvelope is that of version 2c: the community.
type communityEnvelope []byte

func (c communityEnvelope) size(n int) int {
	var scratch [8]byte
	return elementSize(len(appendInteger(scratch[:0], version2c)) + elementSize(len(c)) + n)
}

func (c communityEnvelope) wrap(pduElement []byte) []byte {
	message := appendInteger(nil, version2c)
	message = appendElement(message, tagText, c)
	return appendElement(nil, tagSequence, append(message, pduElement...))
}

// encodeMessage writes a message of version 2c.
func encodeMessage(community []byte, p pdu, list []byte) []byte {
	return communityEnvelope(community).wrap(encodePDU(p, list))
}
