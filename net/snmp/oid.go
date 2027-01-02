// SPDX-License-Identifier: BSD-3-Clause

package snmp

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ErrValue means that a value cannot be used or written: it is not of the form that SNMP has.
var ErrValue = errors.New("snmp: value does not fit")

// maxParts is the most parts of an OID (RFC 2578, section 3.5).
const maxParts = 128

// OID is an object identifier.
type OID []uint32

// ParseOID reads numbers with dots between them, such as 1.3.6.1, with or without a dot in front. The error wraps ErrValue.
func ParseOID(s string) (OID, error) {
	s = strings.TrimPrefix(s, ".")
	if strings.Count(s, ".") >= maxParts {
		return nil, fmt.Errorf("%w: an OID of more than %d parts", ErrValue, maxParts)
	}
	var o OID
	for part := range strings.SplitSeq(s, ".") {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("%w: a part of an OID is not a number of 32 bits", ErrValue)
		}
		o = append(o, uint32(n))
	}
	return o, nil
}

// String writes the parts with dots between them, and no dot in front.
func (o OID) String() string {
	var b []byte
	for i, part := range o {
		if i > 0 {
			b = append(b, '.')
		}
		b = strconv.AppendUint(b, uint64(part), 10)
	}
	return string(b)
}

// Compare returns -1, 0 or 1 as o is before, equal to or after p in the order in which an agent is walked.
func (o OID) Compare(p OID) int { return slices.Compare(o, p) }

// Append returns a new OID of the parts of o and then those given.
func (o OID) Append(parts ...uint32) OID { return slices.Concat(o, parts) }
