// SPDX-License-Identifier: BSD-3-Clause

package rmcp

import (
	"bytes"
	"slices"
	"testing"
)

// The suites of the specification's table, and their records.
var defined = map[uint8]struct {
	suite  Suite
	record string
}{
	0:  {Suite{0, AuthenticationNone, IntegrityNone, ConfidentialityNone, true}, "c000 00 40 80"},
	1:  {Suite{1, AuthenticationHMACSHA1, IntegrityNone, ConfidentialityNone, true}, "c001 01 40 80"},
	2:  {Suite{2, AuthenticationHMACSHA1, IntegrityHMACSHA1, ConfidentialityNone, true}, "c002 01 41 80"},
	3:  {Suite{3, AuthenticationHMACSHA1, IntegrityHMACSHA1, ConfidentialityAESCBC128, true}, "c003 01 41 81"},
	4:  {Suite{4, AuthenticationHMACSHA1, IntegrityHMACSHA1, ConfidentialityXRC4128, true}, "c004 01 41 82"},
	5:  {Suite{5, AuthenticationHMACSHA1, IntegrityHMACSHA1, ConfidentialityXRC440, true}, "c005 01 41 83"},
	6:  {Suite{6, AuthenticationHMACMD5, IntegrityNone, ConfidentialityNone, true}, "c006 02 40 80"},
	7:  {Suite{7, AuthenticationHMACMD5, IntegrityHMACMD5, ConfidentialityNone, true}, "c007 02 42 80"},
	8:  {Suite{8, AuthenticationHMACMD5, IntegrityHMACMD5, ConfidentialityAESCBC128, true}, "c008 02 42 81"},
	9:  {Suite{9, AuthenticationHMACMD5, IntegrityHMACMD5, ConfidentialityXRC4128, true}, "c009 02 42 82"},
	10: {Suite{10, AuthenticationHMACMD5, IntegrityHMACMD5, ConfidentialityXRC440, true}, "c00a 02 42 83"},
	11: {Suite{11, AuthenticationHMACMD5, IntegrityMD5, ConfidentialityNone, true}, "c00b 02 43 80"},
	12: {Suite{12, AuthenticationHMACMD5, IntegrityMD5, ConfidentialityAESCBC128, true}, "c00c 02 43 81"},
	13: {Suite{13, AuthenticationHMACMD5, IntegrityMD5, ConfidentialityXRC4128, true}, "c00d 02 43 82"},
	14: {Suite{14, AuthenticationHMACMD5, IntegrityMD5, ConfidentialityXRC440, true}, "c00e 02 43 83"},
	15: {Suite{15, AuthenticationHMACSHA256, IntegrityNone, ConfidentialityNone, true}, "c00f 03 40 80"},
	16: {Suite{16, AuthenticationHMACSHA256, IntegrityHMACSHA256, ConfidentialityNone, true}, "c010 03 44 80"},
	17: {Suite{17, AuthenticationHMACSHA256, IntegrityHMACSHA256, ConfidentialityAESCBC128, true}, "c011 03 44 81"},
	18: {Suite{18, AuthenticationHMACSHA256, IntegrityHMACSHA256, ConfidentialityXRC4128, true}, "c012 03 44 82"},
	19: {Suite{19, AuthenticationHMACSHA256, IntegrityHMACSHA256, ConfidentialityXRC440, true}, "c013 03 44 83"},
}

func TestSuites(t *testing.T) {
	for i := range 0x100 {
		id := uint8(i)
		want, known := defined[id]
		if got, ok := LookupSuite(id); ok != known || got != want.suite {
			t.Errorf("suite %d is %+v, %v, want %+v, %v", id, got, ok, want.suite, known)
		}
		if !known {
			continue
		}
		before := []byte{0xaa}
		if got, record := want.suite.AppendRecord(before), fromHex("aa"+want.record); !bytes.Equal(got, record) {
			t.Errorf("suite %d is listed as %x, want %x", id, got, record)
		}
	}
}

func TestServes(t *testing.T) {
	var got []uint8
	for id := range uint8(20) {
		if s, ok := LookupSuite(id); ok && Serves(s) {
			got = append(got, id)
		}
	}
	if want := []uint8{0, 1, 2, 3, 6, 7, 8, 15, 16, 17}; !slices.Equal(got, want) {
		t.Errorf("the suites served are %d, want %d", got, want)
	}
	for i := range 0x100 {
		n := uint8(i)
		for _, c := range []struct {
			name   string
			suite  Suite
			served []uint8
		}{
			{"authentication", Suite{Authentication: Authentication(n)}, []uint8{0, 1, 2, 3}},
			{"integrity", Suite{Integrity: Integrity(n)}, []uint8{0, 1, 2, 4}},
			{"confidentiality", Suite{Confidentiality: Confidentiality(n)}, []uint8{0, 1}},
		} {
			if got, want := Serves(c.suite), slices.Contains(c.served, n); got != want {
				t.Errorf("%s %#02x: served %v, want %v", c.name, n, got, want)
			}
		}
	}
}
