// SPDX-License-Identifier: BSD-3-Clause

// The part of the Basic Encoding Rules that SNMP allows (RFC 3417, section 8): tags of one byte and definite lengths.

package snmp

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
)

// errMalformed means that the bytes read break a rule of their format. Errors name the rule and never quote the bytes, which
// may hold a community.
var errMalformed = errors.New("snmp: malformed")

func malformed(rule string) error { return fmt.Errorf("%w: %s", errMalformed, rule) }

const (
	tagInteger   = 0x02
	tagText      = 0x04
	tagNull      = 0x05
	tagObjectID  = 0x06
	tagSequence  = 0x30
	tagAddress   = 0x40
	tagCounter   = 0x41
	tagGauge     = 0x42
	tagTicks     = 0x43
	tagCounter64 = 0x46

	tagNoSuchObject   = 0x80
	tagNoSuchInstance = 0x81
	tagEndOfView      = 0x82
)

// maxLengthBytes is the most bytes of a length, after the byte that says how many.
const maxLengthBytes = 4

// reader takes one element after the other. The first rule that is broken stays in err, and all reads after it give zero.
type reader struct {
	b   []byte
	err error
}

func (r *reader) fail(rule string) {
	if r.err == nil {
		r.err = malformed(rule)
	}
	r.b = nil
}

// next returns the tag and the content of the next element. The content shares memory with the input.
func (r *reader) next() (byte, []byte) {
	if len(r.b) < 2 {
		r.fail("short element")
		return 0, nil
	}
	tag, n, rest := r.b[0], uint64(r.b[1]), r.b[2:]
	if tag&0x1f == 0x1f {
		r.fail("a tag of more than one byte")
		return 0, nil
	}
	if n >= 0x80 {
		count := int(n & 0x7f)
		if count == 0 || count > maxLengthBytes || count > len(rest) {
			r.fail("length")
			return 0, nil
		}
		n = 0
		for _, c := range rest[:count] {
			n = n<<8 | uint64(c)
		}
		rest = rest[count:]
	}
	if n > uint64(len(rest)) {
		r.fail("length past the end")
		return 0, nil
	}
	r.b = rest[n:]
	return tag, rest[:n]
}

// element returns the content of the next element, which has to have the tag.
func (r *reader) element(tag byte) []byte {
	got, content := r.next()
	if r.err == nil && got != tag {
		r.fail("another tag than the one that belongs here")
		return nil
	}
	return content
}

// end fails if anything is left.
func (r *reader) end() {
	if len(r.b) != 0 {
		r.fail("bytes after the last element")
	}
}

func (r *reader) integer() int32 {
	content := r.element(tagInteger)
	if r.err != nil {
		return 0
	}
	n, err := signed(content)
	if err != nil {
		r.err = err
	}
	return n
}

func signed(b []byte) (int32, error) {
	if len(b) == 0 || len(b) > 4 {
		return 0, malformed("length of an integer")
	}
	n := int32(int8(b[0]))
	for _, c := range b[1:] {
		n = n<<8 | int32(c)
	}
	return n, nil
}

// unsigned reads a number of at most size bytes. Some write no leading zero before a high bit, which is read as meant.
func unsigned(b []byte, size int) (uint64, error) {
	if len(b) == size+1 && b[0] == 0 {
		b = b[1:]
	}
	if len(b) == 0 || len(b) > size {
		return 0, malformed("length of a number")
	}
	var n uint64
	for _, c := range b {
		n = n<<8 | uint64(c)
	}
	return n, nil
}

func decodeOID(b []byte) (OID, error) {
	if len(b) == 0 {
		return nil, malformed("empty OID")
	}
	var o OID
	var n uint64
	start := true
	for _, c := range b {
		if start && c == 0x80 {
			return nil, malformed("a part of an OID with a leading zero")
		}
		n = n<<7 | uint64(c&0x7f)
		if n > math.MaxUint32 {
			return nil, malformed("a part of an OID over 32 bits")
		}
		if start = c&0x80 == 0; !start {
			continue
		}
		// The first number holds the first two parts.
		if o == nil {
			first := min(n/40, 2)
			o = append(make(OID, 0, min(len(b)+1, maxParts)), uint32(first))
			n -= 40 * first
		}
		if len(o) == maxParts {
			return nil, malformed("an OID of too many parts")
		}
		o = append(o, uint32(n))
		n = 0
	}
	if !start {
		return nil, malformed("an OID that ends within a part")
	}
	return o, nil
}

func appendElement(b []byte, tag byte, content []byte) []byte {
	b = append(b, tag)
	if n := len(content); n < 0x80 {
		b = append(b, byte(n))
	} else {
		count := lengthBytes(n)
		b = append(b, 0x80|byte(count))
		for i := count - 1; i >= 0; i-- {
			b = append(b, byte(n>>(8*i)))
		}
	}
	return append(b, content...)
}

func lengthBytes(n int) int { return (bits.Len(uint(n)) + 7) / 8 }

// elementSize is the bytes of an element whose content has n.
func elementSize(n int) int {
	if n < 0x80 {
		return 2 + n
	}
	return 2 + lengthBytes(n) + n
}

func appendInteger(b []byte, n int32) []byte {
	// One byte for each 8 bits that the number and its sign need.
	size := bits.Len32(uint32(n^n>>31))/8 + 1
	b = append(b, tagInteger, byte(size))
	for i := size - 1; i >= 0; i-- {
		b = append(b, byte(n>>(8*i)))
	}
	return b
}

func appendUnsigned(b []byte, tag byte, n uint64) []byte {
	size := bits.Len64(n)/8 + 1
	b = append(b, tag, byte(size))
	for i := size - 1; i >= 0; i-- {
		b = append(b, byte(n>>(8*i)))
	}
	return b
}

func appendOID(b []byte, o OID) ([]byte, error) {
	if len(o) < 2 || len(o) > maxParts || o[0] > 2 || o[0] < 2 && o[1] >= 40 || o[1] > math.MaxUint32-80 {
		return nil, ErrValue
	}
	content := appendPart(make([]byte, 0, 2*len(o)), 40*o[0]+o[1])
	for _, part := range o[2:] {
		content = appendPart(content, part)
	}
	return appendElement(b, tagObjectID, content), nil
}

// appendPart writes a number in groups of 7 bits, each but the last with its high bit set.
func appendPart(b []byte, n uint32) []byte {
	for i := (max(bits.Len32(n), 1) - 1) / 7; i > 0; i-- {
		b = append(b, 0x80|byte(n>>(7*i)))
	}
	return append(b, byte(n&0x7f))
}
