// SPDX-License-Identifier: BSD-3-Clause

package rmcp

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"fmt"
	"io"
	"slices"
)

// Cipher holds the keys of one session. It encrypts and authenticates the session's packets in both directions, as the
// session's cipher suite says. Get one from Handshake.Cipher: the zero Cipher refuses every packet with ErrProtection.
// Like a Key, a Cipher prints as a fixed word.
type Cipher struct {
	keys func() *sessionKeys // a func so that fmt cannot print the keys, as in Key
}

type sessionKeys struct {
	integrity hmacAlgorithm
	k1        []byte       // the key of the integrity algorithm
	block     cipher.Block // nil in a session without encryption
}

// Format prints the word "Cipher", whatever the verb.
func (Cipher) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "Cipher") }

func (k *sessionKeys) encrypted() bool     { return k.block != nil }
func (k *sessionKeys) authenticated() bool { return k.integrity.newHash != nil }

// Protects reports whether the session's packets are encrypted, and whether they are authenticated. Both are false for the
// zero Cipher.
func (c Cipher) Protects() (encrypted, authenticated bool) {
	if c.keys == nil {
		return false, false
	}
	keys := c.keys()
	return keys.encrypted(), keys.authenticated()
}

// Seal protects a packet of the session and returns its datagram. The packet must have a session id, a sequence number and a
// payload, and must not come from a protected datagram that Decode read; otherwise Seal returns ErrValue. It also does so if
// the datagram would be longer than 65507 bytes, the most that UDP carries over IPv4.
//
// iv is the initialization vector of an encrypted packet. The caller must use a new one for each packet. A suite without
// encryption ignores it.
func (c Cipher) Seal(p Packet, iv [16]byte) ([]byte, error) {
	if c.keys == nil {
		return nil, ErrProtection
	}
	keys := c.keys()
	if p.SessionID == 0 || p.Sequence == 0 || !p.writable() {
		return nil, ErrValue
	}
	p.protection = protection{encrypted: keys.encrypted(), authenticated: keys.authenticated()}
	if p.protection.encrypted {
		p.Payload = encrypt(keys.block, iv, p.Payload)
	}
	b := appendPacket(nil, p)
	if p.protection.authenticated {
		b = append(b, integrityTrailer(len(p.Payload))...)
		b = append(b, keys.integrity.cut(keys.k1, b[rmcpSize:])...)
	}
	if len(b) > maxDatagram {
		return nil, ErrValue
	}
	return b, nil
}

// Open checks a packet that Decode read and returns its payload, decrypted. The payload is a copy, and the packet's own memory
// does not change. The caller finds the Cipher and the Window that belong to the packet by its session id.
//
// Open checks these in turn, and stops at the first that fails: the packet is protected exactly as the suite says
// (ErrProtection), the window accepts its sequence number (ErrSequence), its authentication code is right (ErrIntegrity), and
// its padding is right (ErrMalformed). Only then is the sequence number marked as used, so a forged packet cannot use up a
// number. A nil window accepts no number.
func (c Cipher) Open(p Packet, w *Window) ([]byte, error) {
	if c.keys == nil {
		return nil, ErrProtection
	}
	keys := c.keys()
	if p.protection.encrypted != keys.encrypted() || p.protection.authenticated != keys.authenticated() {
		return nil, ErrProtection
	}
	if !w.accepts(p.Sequence) {
		return nil, ErrSequence
	}
	if p.protection.authenticated && !hmac.Equal(p.protection.code, keys.integrity.cut(keys.k1, p.protection.signed)) {
		return nil, ErrIntegrity
	}
	var payload []byte
	if p.protection.encrypted {
		var err error
		if payload, err = decrypt(keys.block, p.Payload); err != nil {
			return nil, err
		}
	} else {
		payload = slices.Clone(p.Payload)
	}
	w.take(p.Sequence)
	return payload, nil
}

// encrypt returns the initialization vector and, after it, the payload and its padding encrypted. The padding is the bytes 1,
// 2, 3 and so on, as many as fill the last block, and then their count.
func encrypt(block cipher.Block, iv [aes.BlockSize]byte, payload []byte) []byte {
	plain := slices.Clone(payload)
	pad := -(len(plain) + 1) & (aes.BlockSize - 1)
	for i := 1; i <= pad; i++ {
		plain = append(plain, byte(i))
	}
	plain = append(plain, byte(pad))
	cipher.NewCBCEncrypter(block, iv[:]).CryptBlocks(plain, plain)
	return append(iv[:], plain...)
}

// decrypt undoes encrypt: b is an initialization vector and the ciphertext after it. It checks the padding and removes it.
func decrypt(block cipher.Block, b []byte) ([]byte, error) {
	if len(b) < 2*aes.BlockSize || len(b)%aes.BlockSize != 0 {
		return nil, malformed("encrypted length")
	}
	plain := make([]byte, len(b)-aes.BlockSize)
	cipher.NewCBCDecrypter(block, b[:aes.BlockSize]).CryptBlocks(plain, b[aes.BlockSize:])
	last := len(plain) - 1
	pad := int(plain[last])
	// Some firmware adds a whole block of padding to a payload that needs none, so 16 bytes are accepted too.
	if pad > aes.BlockSize || pad >= last {
		return nil, malformed("confidentiality pad length")
	}
	for i, c := range plain[last-pad : last] {
		if int(c) != i+1 {
			return nil, malformed("confidentiality padding")
		}
	}
	return plain[:last-pad], nil
}

// Window remembers which sequence numbers one end of a session has received, so that Cipher.Open accepts each number once.
//
// A new session starts with the zero Window. The first packet may have any number, since some consoles also count the
// datagrams they sent before the session. After that, a number is accepted if it is new and at most 15 above or 16 below the
// highest so far. After the largest number comes 1: zero is never accepted. A Window is not safe for concurrent use.
type Window struct {
	started bool
	highest uint32
	// Bit i of missing is set while the number highest-(i+1) has not been received.
	missing uint16
}

// accepts reports whether a packet with this number may be opened.
func (w *Window) accepts(n uint32) bool {
	if w == nil || n == 0 {
		return false
	}
	if !w.started {
		return true
	}
	// These subtractions are modulo 2^32, so they stay right when the numbers start again from 1.
	switch ahead, behind := n-w.highest, w.highest-n; {
	case ahead == 0:
		return false
	case ahead <= 15:
		return true
	default:
		return behind <= 16 && w.missing&(1<<(behind-1)) != 0
	}
}

// take marks a number as received. The caller has asked accepts first.
func (w *Window) take(n uint32) {
	if !w.started {
		*w = Window{started: true, highest: n, missing: 0xffff}
		return
	}
	ahead, behind := n-w.highest, w.highest-n
	if ahead > 15 {
		w.missing &^= 1 << (behind - 1)
		return
	}
	// Shift the old numbers down. The numbers between the old highest and the new one have not been received.
	w.missing = w.missing<<ahead | (1<<(ahead-1) - 1)
	w.highest = n
}
