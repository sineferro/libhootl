// SPDX-License-Identifier: BSD-3-Clause

package rmcp

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"  //nolint:gosec // as the protocol has it
	"crypto/sha1" //nolint:gosec // as the protocol has it
	"crypto/sha256"
	"hash"
)

// The three kinds of algorithm. Each value is the number that stands for the algorithm in a session setup. A value read from
// the network may be a number that the specification does not define.
type (
	Authentication  uint8
	Integrity       uint8
	Confidentiality uint8
)

// The algorithms that the specification's cipher suites use.
const (
	AuthenticationNone       Authentication = 0x00
	AuthenticationHMACSHA1   Authentication = 0x01
	AuthenticationHMACMD5    Authentication = 0x02
	AuthenticationHMACSHA256 Authentication = 0x03

	IntegrityNone       Integrity = 0x00
	IntegrityHMACSHA1   Integrity = 0x01
	IntegrityHMACMD5    Integrity = 0x02
	IntegrityMD5        Integrity = 0x03
	IntegrityHMACSHA256 Integrity = 0x04

	ConfidentialityNone      Confidentiality = 0x00
	ConfidentialityAESCBC128 Confidentiality = 0x01
	ConfidentialityXRC4128   Confidentiality = 0x02
	ConfidentialityXRC440    Confidentiality = 0x03
)

// Suite is a cipher suite: its id and its algorithms.
//
// Get a Suite from LookupSuite. A Handshake refuses any other, also the zero Suite. Suite 0 checks no password and protects no
// packet, so it has to be asked for by its id.
type Suite struct {
	ID              uint8
	Authentication  Authentication
	Integrity       Integrity
	Confidentiality Confidentiality
	defined         bool // it is from suiteTable
}

// suiteTable is the specification's table of cipher suites. Ids that the specification leaves to vendors are not in it, since
// such an id does not tell which algorithms are meant.
var suiteTable = [...]Suite{
	{0, AuthenticationNone, IntegrityNone, ConfidentialityNone, true},
	{1, AuthenticationHMACSHA1, IntegrityNone, ConfidentialityNone, true},
	{2, AuthenticationHMACSHA1, IntegrityHMACSHA1, ConfidentialityNone, true},
	{3, AuthenticationHMACSHA1, IntegrityHMACSHA1, ConfidentialityAESCBC128, true},
	{4, AuthenticationHMACSHA1, IntegrityHMACSHA1, ConfidentialityXRC4128, true},
	{5, AuthenticationHMACSHA1, IntegrityHMACSHA1, ConfidentialityXRC440, true},
	{6, AuthenticationHMACMD5, IntegrityNone, ConfidentialityNone, true},
	{7, AuthenticationHMACMD5, IntegrityHMACMD5, ConfidentialityNone, true},
	{8, AuthenticationHMACMD5, IntegrityHMACMD5, ConfidentialityAESCBC128, true},
	{9, AuthenticationHMACMD5, IntegrityHMACMD5, ConfidentialityXRC4128, true},
	{10, AuthenticationHMACMD5, IntegrityHMACMD5, ConfidentialityXRC440, true},
	{11, AuthenticationHMACMD5, IntegrityMD5, ConfidentialityNone, true},
	{12, AuthenticationHMACMD5, IntegrityMD5, ConfidentialityAESCBC128, true},
	{13, AuthenticationHMACMD5, IntegrityMD5, ConfidentialityXRC4128, true},
	{14, AuthenticationHMACMD5, IntegrityMD5, ConfidentialityXRC440, true},
	{15, AuthenticationHMACSHA256, IntegrityNone, ConfidentialityNone, true},
	{16, AuthenticationHMACSHA256, IntegrityHMACSHA256, ConfidentialityNone, true},
	{17, AuthenticationHMACSHA256, IntegrityHMACSHA256, ConfidentialityAESCBC128, true},
	{18, AuthenticationHMACSHA256, IntegrityHMACSHA256, ConfidentialityXRC4128, true},
	{19, AuthenticationHMACSHA256, IntegrityHMACSHA256, ConfidentialityXRC440, true},
}

// MostSuites is how many cipher suites the LAN configuration of a channel has room for.
const MostSuites = 16

// LookupSuite returns the cipher suite that the specification defines under an id, and false if it defines none. This package
// does not compute the algorithms of every suite: ask Serves.
func LookupSuite(id uint8) (Suite, bool) {
	for _, s := range suiteTable {
		if s.ID == id {
			return s, true
		}
	}
	return Suite{}, false
}

// AppendRecord appends the suite's record in the form of a Get Channel Cipher Suites answer. The record always names three
// algorithms, even those that are none.
func (s Suite) AppendRecord(b []byte) []byte {
	return append(b, 0xc0, s.ID, byte(s.Authentication), 0x40|byte(s.Integrity), 0x80|byte(s.Confidentiality))
}

// Serves reports whether this package computes every algorithm of the suite.
func Serves(s Suite) bool {
	_, ok := s.algorithms()
	return ok
}

// algorithms is the code behind the three algorithms of a suite. The zero value is that of suite 0, whose algorithms are none.
type algorithms struct {
	authentication, integrity hmacAlgorithm
	// newBlock makes the block cipher from the session's encryption key. It is nil where nothing is encrypted.
	newBlock func(key []byte) (cipher.Block, error)
}

// algorithms returns the code behind a suite, and false if this package lacks any of it. Every key and every Cipher is made
// from the result, so an algorithm without code here cannot protect anything.
func (s Suite) algorithms() (a algorithms, ok bool) {
	switch s.Authentication {
	case AuthenticationNone:
	case AuthenticationHMACSHA1:
		a.authentication = hmacAlgorithm{sha1.New, 12}
	case AuthenticationHMACMD5:
		a.authentication = hmacAlgorithm{md5.New, 16}
	case AuthenticationHMACSHA256:
		a.authentication = hmacAlgorithm{sha256.New, 16}
	default:
		return algorithms{}, false
	}
	switch s.Integrity {
	case IntegrityNone:
	case IntegrityHMACSHA1:
		a.integrity = hmacAlgorithm{sha1.New, 12}
	case IntegrityHMACMD5:
		a.integrity = hmacAlgorithm{md5.New, 16}
	case IntegrityHMACSHA256:
		a.integrity = hmacAlgorithm{sha256.New, 16}
	default:
		return algorithms{}, false
	}
	switch s.Confidentiality {
	case ConfidentialityNone:
	case ConfidentialityAESCBC128:
		a.newBlock = func(key []byte) (cipher.Block, error) { return aes.NewCipher(key[:16]) }
	default:
		return algorithms{}, false
	}
	return a, true
}

// hmacAlgorithm is an HMAC algorithm. The zero value is the algorithm none, whose codes are empty.
type hmacAlgorithm struct {
	newHash func() hash.Hash
	size    int // of the shortened code, in bytes
}

// code returns the whole authentication code of the parts, joined.
func (a hmacAlgorithm) code(key []byte, parts ...[]byte) []byte {
	if a.newHash == nil {
		return nil
	}
	m := hmac.New(a.newHash, key)
	for _, p := range parts {
		m.Write(p)
	}
	return m.Sum(nil)
}

// cut returns the code shortened to its first size bytes, as RAKP Message 4 and the packets of a session carry it.
func (a hmacAlgorithm) cut(key []byte, parts ...[]byte) []byte { return a.code(key, parts...)[:a.size] }
