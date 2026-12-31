// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf16"
)

var le = binary.LittleEndian

// guid is the name of a file, of a kind of volume or of the owner of a variable, as it is in an image.
type guid [16]byte

func (g guid) String() string {
	return fmt.Sprintf("%08x-%04x-%04x-%x-%x", le.Uint32(g[:]), le.Uint16(g[4:]), le.Uint16(g[6:]), g[8:10], g[10:])
}

// MarshalText is of encoding.TextMarshaler.
func (g guid) MarshalText() ([]byte, error) { return []byte(g.String()), nil }

func parseGUID(s string) (g guid, ok bool) {
	b, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	if err != nil || len(b) != len(g) {
		return g, false
	}
	le.PutUint32(g[:], binary.BigEndian.Uint32(b))
	le.PutUint16(g[4:], binary.BigEndian.Uint16(b[4:]))
	le.PutUint16(g[6:], binary.BigEndian.Uint16(b[6:]))
	copy(g[8:], b[8:])
	return g, strings.EqualFold(g.String(), s)
}

func mustGUID(s string) guid {
	g, ok := parseGUID(s)
	if !ok {
		panic(s)
	}
	return g
}

// text16 returns the text in characters of 16 bits that b begins with, and the bytes that it takes with the zero behind it.
func text16(b []byte) (s string, size int, ok bool) {
	var all []uint16
	for i := 0; i+1 < len(b); i += 2 {
		c := le.Uint16(b[i:])
		if c == 0 {
			return string(utf16.Decode(all)), i + 2, true
		}
		all = append(all, c)
	}
	return "", 0, false
}
