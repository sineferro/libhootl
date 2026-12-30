// SPDX-License-Identifier: BSD-3-Clause

package rmcp

import (
	"bytes"
	"crypto/hmac"
	"encoding/binary"
	"fmt"
	"io"
)

const keySize = 20 // of a password or BMC key, in bytes

// Key is a user's password or a BMC key (the specification's K_G). It always prints as a fixed word, also inside another
// value, so a secret does not reach a log.
//
// For a user, get the Key from NewKey, also for an empty password. A Handshake refuses the zero Key as the user's, so an error of
// NewKey that was overlooked lets nobody in. As the BMC key, the zero Key means that there is none.
type Key struct {
	// The bytes are behind a func because fmt does not call Format on a Key in an unexported field. It would print an array,
	// and with some verbs also what a pointer points to.
	get func() *[keySize]byte
}

// Format prints the word "Key", whatever the verb.
func (Key) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "Key") }

// NewKey makes a Key from a copy of secret. It returns ErrKeyLength if secret is longer than 20 bytes, rather than cut it.
func NewKey(secret []byte) (Key, error) {
	if len(secret) > keySize {
		return Key{}, ErrKeyLength
	}
	k := new([keySize]byte)
	copy(k[:], secret)
	return Key{func() *[keySize]byte { return k }}, nil
}

// bytes returns the key, padded with zeros to 20 bytes as the specification asks. The Key must not be the zero Key.
func (k Key) bytes() []byte { return k.get()[:] }

// IsZero reports whether the Key was never set. It is false for a Key that NewKey made from an empty password.
func (k Key) IsZero() bool { return k.get == nil }

func (k Key) null() bool { return k.get == nil || *k.get() == [keySize]byte{} }

// Handshake holds what both ends of a session setup know after RAKP Message 2. From it each end computes the codes of the RAKP
// messages, checks those of the other end, and in the end gets the Cipher of the session.
//
// The methods return ErrUnserved if Suite is not exactly as LookupSuite returns it, or if Serves is false for it. They return
// ErrNameLength if User is longer than 16 bytes, and ErrNoKey if the user's key is the zero Key. Under suite 0 all codes are
// empty, and no password is checked.
type Handshake struct {
	Suite                                   Suite
	ConsoleID, SystemID                     uint32
	ConsoleRandom, SystemRandom, SystemGUID [16]byte
	Role                                    Role // the byte of RAKP Message 1 unchanged, with its reserved bits
	User                                    string
}

// algorithms checks the fields of the handshake and the user's key, and returns the code behind the suite.
func (h Handshake) algorithms(user Key) (algorithms, error) {
	a, ok := h.Suite.algorithms()
	if s, defined := LookupSuite(h.Suite.ID); !ok || !defined || s != h.Suite {
		return algorithms{}, unserved("cipher suite")
	}
	if len(h.User) > maxName {
		return algorithms{}, ErrNameLength
	}
	if user.IsZero() {
		return algorithms{}, ErrNoKey
	}
	return a, nil
}

func le32(n uint32) []byte { return binary.LittleEndian.AppendUint32(nil, n) }

// nameField returns the role and the user name in the form that goes into the codes of messages 2 and 3 and into the session
// integrity key.
func (h Handshake) nameField() []byte {
	return append([]byte{byte(h.Role), byte(len(h.User) & 0xff)}, h.User...)
}

// sik returns the session integrity key, from which the other keys of the session are made. It is made with the BMC key, or
// with the user's key if there is no BMC key.
func (h Handshake) sik(a algorithms, user, bmc Key) []byte {
	if bmc.null() {
		bmc = user
	}
	return a.authentication.code(bmc.bytes(), h.ConsoleRandom[:], h.SystemRandom[:], h.nameField())
}

// RAKP2Code returns the code of RAKP Message 2. With it the managed system proves that it knows the user's password. With
// AuthenticationNone this code, like those of messages 3 and 4, is empty.
func (h Handshake) RAKP2Code(user Key) ([]byte, error) {
	a, err := h.algorithms(user)
	if err != nil {
		return nil, err
	}
	return a.authentication.code(user.bytes(), le32(h.ConsoleID), le32(h.SystemID), h.ConsoleRandom[:], h.SystemRandom[:],
		h.SystemGUID[:], h.nameField()), nil
}

// RAKP3Code returns the code of RAKP Message 3. With it the console proves that it knows the user's password.
func (h Handshake) RAKP3Code(user Key) ([]byte, error) {
	a, err := h.algorithms(user)
	if err != nil {
		return nil, err
	}
	return a.authentication.code(user.bytes(), h.SystemRandom[:], le32(h.ConsoleID), h.nameField()), nil
}

// RAKP4Code returns the integrity check value of RAKP Message 4. With it the managed system proves that it has the same session
// keys. For a managed system without a BMC key, pass the zero Key as bmc.
func (h Handshake) RAKP4Code(user, bmc Key) ([]byte, error) {
	a, err := h.algorithms(user)
	if err != nil {
		return nil, err
	}
	return a.authentication.cut(h.sik(a, user, bmc), h.ConsoleRandom[:], le32(h.SystemID), h.SystemGUID[:]), nil
}

func verify(code, want []byte, err error) error {
	if err != nil {
		return err
	}
	if !hmac.Equal(code, want) {
		return ErrIntegrity
	}
	return nil
}

// VerifyRAKP2 returns ErrIntegrity if code is not the RAKP2Code. It compares in constant time.
func (h Handshake) VerifyRAKP2(code []byte, user Key) error {
	want, err := h.RAKP2Code(user)
	return verify(code, want, err)
}

// VerifyRAKP3 returns ErrIntegrity if code is not the RAKP3Code. It compares in constant time.
func (h Handshake) VerifyRAKP3(code []byte, user Key) error {
	want, err := h.RAKP3Code(user)
	return verify(code, want, err)
}

// VerifyRAKP4 returns ErrIntegrity if code is not the RAKP4Code. It compares in constant time.
func (h Handshake) VerifyRAKP4(code []byte, user, bmc Key) error {
	want, err := h.RAKP4Code(user, bmc)
	return verify(code, want, err)
}

// Cipher makes the session's keys and returns the Cipher that uses them. Call it once the codes are verified.
func (h Handshake) Cipher(user, bmc Key) (Cipher, error) {
	a, err := h.algorithms(user)
	if err != nil {
		return Cipher{}, err
	}
	sik := h.sik(a, user, bmc)
	keys := &sessionKeys{integrity: a.integrity, k1: a.authentication.code(sik, bytes.Repeat([]byte{1}, 20))}
	if a.newBlock != nil {
		if keys.block, err = a.newBlock(a.authentication.code(sik, bytes.Repeat([]byte{2}, 20))); err != nil {
			return Cipher{}, err
		}
	}
	return Cipher{func() *sessionKeys { return keys }}, nil
}
