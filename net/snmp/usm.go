// SPDX-License-Identifier: BSD-3-Clause

// The users of version 3: the User-based Security Model (RFC 3414), with the digests of RFC 7860 and the privacy of RFC 3826.

package snmp

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // as the protocol has it
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"time"
)

// AuthProtocol is how a user proves who it is.
type AuthProtocol uint8

// The protocols that prove a user: none, HMAC-SHA-1-96 (RFC 3414), and HMAC-SHA-256 and HMAC-SHA-512 as usmHMAC192SHA256 and
// usmHMAC384SHA512 (RFC 7860). MD5 is retired and not served.
const (
	NoAuth AuthProtocol = iota
	SHA1
	SHA256
	SHA512
)

// PrivacyProtocol is how the messages of a user are encrypted.
type PrivacyProtocol uint8

// The protocols that encrypt: none, and AES-128 in CFB (RFC 3826). DES is retired and not served.
const (
	NoPrivacy PrivacyProtocol = iota
	AES128
)

// User is a user of version 3. It is answered at its own level only: with a proof if Auth says one, and encrypted if Privacy
// says so, and never with less or more. Printing a User shows its name only.
type User struct {
	// Name is 1 to 32 bytes.
	Name string
	Auth AuthProtocol
	// AuthSecret is the password of Auth, 8 bytes at least.
	AuthSecret string
	// Privacy needs an Auth.
	Privacy PrivacyProtocol
	// PrivacySecret is the password of Privacy, 8 bytes at least.
	PrivacySecret string
	Write         bool
}

// Format prints the name, whatever the verb, so that a User in a log does not give its passwords away.
func (u User) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "User("+u.Name+")") }

// Engine is what an agent of version 3 is known by.
type Engine struct {
	// ID is 5 to 32 bytes that no other engine has. The keys of the users are made for it.
	ID []byte
	// Boots counts the starts of the engine, up to 2147483647. It has to be higher at each start, or a message that was heard
	// before the start can be sent once more.
	Boots uint32
}

const (
	// enterprise begins an engine ID: the number 32473, which RFC 5612 keeps for examples, with the high bit of RFC 3411.
	enterprise  = "\x80\x00\x7e\xd9"
	engineText  = 4
	engineOctet = 5
	minEngineID = 5
	maxEngineID = 32
	maxUserName = 32
	minSecret   = 8
	// secretStream is the bytes of the repeated password that are hashed to a key (RFC 3414, appendix A.2).
	secretStream = 1 << 20
	// timeWindow is how far the time of a message may be from that of the engine (RFC 3414, section 2.2.3).
	timeWindow = 150 * time.Second
	maxBoots   = math.MaxInt32
	saltSize   = 8
)

// bootsEpoch is where NewEngine counts from: 2026-01-01 UTC.
var bootsEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// NewEngine makes the Engine of a simulated thing that starts at start. The ID is made of the name alone, so it is the same in
// each run: the name itself up to 27 bytes, and else a digest of it. Boots are the seconds from 2026 to the start, so they grow
// with each start without anything being kept. Two starts within one second have the same.
func NewEngine(name string, start time.Time) Engine {
	format, rest := byte(engineText), []byte(name)
	if room := maxEngineID - len(enterprise) - 1; len(name) > room {
		digest := sha256.Sum256(rest)
		format, rest = engineOctet, digest[:room]
	}
	seconds := min(max(int64(start.Sub(bootsEpoch)/time.Second), 1), maxBoots)
	return Engine{ID: append(append([]byte(enterprise), format), rest...), Boots: uint32(seconds)}
}

// usmUser is a user with the keys that are made of its passwords. An agent holds pointers to it, which fmt does not follow.
type usmUser struct {
	hash    func() hash.Hash
	digest  int // bytes of the proof in a message
	authKey []byte
	private cipher.Block
	write   bool
}

// authProtocols has the hash of each protocol and the bytes that are kept of its HMAC.
var authProtocols = map[AuthProtocol]struct {
	hash   func() hash.Hash
	digest int
}{SHA1: {sha1.New, 12}, SHA256: {sha256.New, 24}, SHA512: {sha512.New, 48}}

// passwordKey makes the key of a password (RFC 3414, appendix A.2.2), which is not yet that of any engine.
func passwordKey(h func() hash.Hash, password string) []byte {
	sum := h()
	var block [64]byte
	for done, at := 0, 0; done < secretStream; done += len(block) {
		for i := range block {
			block[i] = password[at%len(password)]
			at++
		}
		sum.Write(block[:])
	}
	return sum.Sum(nil)
}

// localize makes the key of one engine from that of a password (RFC 3414, section 2.6).
func localize(h func() hash.Hash, key, engineID []byte) []byte {
	sum := h()
	sum.Write(key)
	sum.Write(engineID)
	sum.Write(key)
	return sum.Sum(nil)
}

// newUser checks a user and makes its keys. Its errors quote neither name nor password.
func newUser(u User, engineID []byte) (*usmUser, error) {
	protocol, authenticated := authProtocols[u.Auth]
	switch {
	case u.Name == "" || len(u.Name) > maxUserName:
		return nil, errors.New("the name is not 1 to 32 bytes")
	case !authenticated && u.Auth != NoAuth || u.Privacy > AES128:
		return nil, errors.New("a protocol that is not served")
	case u.Privacy != NoPrivacy && !authenticated:
		return nil, errors.New("privacy without authentication")
	case !authenticated && u.AuthSecret != "" || u.Privacy == NoPrivacy && u.PrivacySecret != "":
		return nil, errors.New("a password without a protocol")
	case authenticated && len(u.AuthSecret) < minSecret || u.Privacy != NoPrivacy && len(u.PrivacySecret) < minSecret:
		return nil, errors.New("a password of less than 8 bytes")
	}
	user := &usmUser{write: u.Write}
	if !authenticated {
		return user, nil
	}
	user.hash, user.digest = protocol.hash, protocol.digest
	user.authKey = localize(user.hash, passwordKey(user.hash, u.AuthSecret), engineID)
	if u.Privacy == AES128 {
		key := localize(user.hash, passwordKey(user.hash, u.PrivacySecret), engineID)
		block, err := aes.NewCipher(key[:16])
		if err != nil {
			return nil, err
		}
		user.private = block
	}
	return user, nil
}

// sign returns the proof of a message in which the bytes of the proof are zero.
func (u *usmUser) sign(message []byte) []byte {
	mac := hmac.New(u.hash, u.authKey)
	mac.Write(message)
	return mac.Sum(nil)[:u.digest]
}

// verify says whether proof, which is a part of message, is that of the message.
func (u *usmUser) verify(message, proof []byte) bool {
	if len(proof) != u.digest {
		return false
	}
	// Both slices reach to the end of the datagram, so their capacities say where the proof lies.
	at := cap(message) - cap(proof)
	zeroed := append([]byte(nil), message...)
	clear(zeroed[at : at+len(proof)])
	return hmac.Equal(u.sign(zeroed), proof)
}

// crypt encrypts or decrypts with CFB of 128 bits (RFC 3826, section 3.1). The IV is the boots and time of the engine and the
// salt of the message. The standard library's CFB is deprecated.
func crypt(block cipher.Block, iv [aes.BlockSize]byte, in []byte, decrypt bool) []byte {
	out := make([]byte, len(in))
	register := iv
	for i := 0; i < len(in); i += aes.BlockSize {
		var stream [aes.BlockSize]byte
		block.Encrypt(stream[:], register[:])
		n := subtle.XORBytes(out[i:], in[i:min(i+aes.BlockSize, len(in))], stream[:])
		// What goes back into the cipher is what was encrypted.
		if decrypt {
			copy(register[:], in[i:i+n])
		} else {
			copy(register[:], out[i:i+n])
		}
	}
	return out
}
