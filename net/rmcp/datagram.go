// SPDX-License-Identifier: BSD-3-Clause

package rmcp

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/sineferro/libhootl/files/bounded"
)

// Datagram is the content of one RMCP datagram: a Ping, a Pong, a Legacy or a Packet.
type Datagram interface{ datagram() }

// Ping is an ASF Presence Ping, which asks whether a system is there. A ping with the tag FFh gets no answer.
type Ping struct{ Tag uint8 }

// Pong is an ASF Presence Pong, the answer to a Ping. It has the tag of that Ping.
type Pong struct {
	Tag uint8
	// Enterprise is the IANA number of the company that defines what OEM means. Without OEM data it is ASFEnterprise.
	Enterprise, OEM uint32
	// Entities and Interactions are the bits of the Supported Entities and Supported Interactions fields.
	Entities, Interactions uint8
}

// ASFEnterprise is the IANA enterprise number of ASF.
const ASFEnterprise = 4542

// EntitiesIPMI is the value of Pong.Entities for a system that supports IPMI and version 1.0 of ASF.
const EntitiesIPMI = 0x81

// Legacy is an IPMI message in the framing of IPMI 1.5, outside a session and without authentication.
type Legacy struct{ Payload []byte }

// Packet is an RMCP+ packet. Outside a session, SessionID and Sequence are zero, and the packet is not protected.
type Packet struct {
	Type                uint8
	SessionID, Sequence uint32
	// Payload is not protected yet when a caller fills in a packet for Seal or Encode. In a packet of a session that Decode
	// returned, Payload may be encrypted, and is not checked: pass the packet to Cipher.Open.
	Payload []byte

	protection protection
}

// protection is what Decode tells Cipher.Open about a packet. It is zero for a packet that is not protected.
type protection struct {
	encrypted, authenticated bool
	// signed is what the authentication code covers: all from the session header up to the code.
	signed, code []byte
}

// The payload types that this package reads and writes. PayloadSOL is for sessions only, PayloadIPMI goes inside a session or
// outside one, and the others, which set up a session, go outside only.
const (
	PayloadIPMI         uint8 = 0x00
	PayloadSOL          uint8 = 0x01
	PayloadOpenRequest  uint8 = 0x10
	PayloadOpenResponse uint8 = 0x11
	PayloadRAKP1        uint8 = 0x12
	PayloadRAKP2        uint8 = 0x13
	PayloadRAKP3        uint8 = 0x14
	PayloadRAKP4        uint8 = 0x15
)

func (Ping) datagram()   {}
func (Pong) datagram()   {}
func (Legacy) datagram() {}
func (Packet) datagram() {}

const (
	rmcpVersion = 0x06
	classASF    = 0x06
	classIPMI   = 0x07
	// formatRMCPPlus is the value of the header's authentication type that marks an RMCP+ packet.
	formatRMCPPlus = 0x06

	asfPing = 0x80
	asfPong = 0x40

	rmcpSize    = 4
	headerSize  = 12 // of an RMCP+ packet after the RMCP header: format, type, session id, sequence, length
	nextHeader  = 0x07
	maxDatagram = 65507
)

// Decode reads a datagram. The error wraps bounded.ErrTooLong if b is longer than limit. The result may share memory with b.
//
// A packet of a session is not checked against the session's keys: the caller passes it to Cipher.Open for that. Decode
// ignores the RMCP sequence number, since IPMI does not use RMCP acknowledgements, and the session sequence number of a packet
// outside a session.
func Decode(b []byte, limit int) (Datagram, error) {
	if len(b) > limit {
		return nil, fmt.Errorf("rmcp: the datagram is %w", bounded.ErrTooLong)
	}
	if len(b) < rmcpSize {
		return nil, malformed("short RMCP header")
	}
	if b[0] != rmcpVersion {
		return nil, malformed("RMCP version")
	}
	if b[3]&0x80 != 0 {
		return nil, unserved("RMCP acknowledgement")
	}
	body := b[rmcpSize:]
	switch b[3] & 0x1f {
	case classASF:
		return decodeASF(body)
	case classIPMI:
		if len(body) == 0 {
			return nil, malformed("short session header")
		}
		if body[0]&0x0f == formatRMCPPlus {
			return decodePacket(body)
		}
		return decodeLegacy(body)
	}
	return nil, unserved("RMCP class")
}

func decodeASF(b []byte) (Datagram, error) {
	const header = 8 // enterprise, type, tag, reserved, data length
	if len(b) < header || len(b)-header != int(b[7]) {
		return nil, malformed("ASF length")
	}
	// Some firmware writes another enterprise number in the header of a pong. A console does not need the number, so any passes.
	if b[4] != asfPong && binary.BigEndian.Uint32(b) != ASFEnterprise {
		return nil, malformed("ASF enterprise")
	}
	tag, data := b[5], b[header:]
	switch b[4] {
	case asfPing:
		if len(data) != 0 {
			return nil, malformed("ping length")
		}
		return Ping{Tag: tag}, nil
	case asfPong:
		if len(data) != 16 {
			return nil, malformed("pong length")
		}
		return Pong{Tag: tag, Enterprise: binary.BigEndian.Uint32(data), OEM: binary.BigEndian.Uint32(data[4:]),
			Entities: data[8], Interactions: data[9]}, nil
	}
	return nil, unserved("ASF message type")
}

// decodeLegacy reads a message with an IPMI 1.5 header: authentication type, sequence number, session id and length.
func decodeLegacy(b []byte) (Datagram, error) {
	if b[0]&0x0f != 0 {
		return nil, unserved("IPMI 1.5 authentication")
	}
	if len(b) < 10 {
		return nil, malformed("short IPMI 1.5 header")
	}
	if binary.LittleEndian.Uint32(b[5:]) != 0 {
		return nil, unserved("IPMI 1.5 session")
	}
	if payload := b[10:]; len(payload) != 0 && len(payload) == int(b[9]) {
		return Legacy{Payload: payload}, nil
	}
	return nil, malformed("payload length")
}

func decodePacket(b []byte) (Datagram, error) {
	if len(b) < headerSize {
		return nil, malformed("short RMCP+ header")
	}
	p := Packet{
		Type:       b[1] & 0x3f,
		SessionID:  binary.LittleEndian.Uint32(b[2:]),
		Sequence:   binary.LittleEndian.Uint32(b[6:]),
		protection: protection{encrypted: b[1]&0x80 != 0, authenticated: b[1]&0x40 != 0},
	}
	if !served(p.Type) {
		return nil, unserved("payload type")
	}
	if p.SessionID == 0 {
		p.Sequence = 0
		if p.protected() {
			return nil, malformed("protection outside a session")
		}
	}
	if !inPlace(p) {
		return nil, malformed("payload type out of place")
	}
	n, rest := int(binary.LittleEndian.Uint16(b[10:])), b[headerSize:]
	if n == 0 || n > len(rest) || n < len(rest) && !p.protection.authenticated {
		return nil, malformed("payload length")
	}
	p.Payload = rest[:n]
	if p.protection.authenticated {
		trailer := integrityTrailer(n)
		if !bytes.HasPrefix(rest[n:], trailer) {
			return nil, malformed("integrity padding")
		}
		end := headerSize + n + len(trailer)
		p.protection.signed, p.protection.code = b[:end], b[end:]
	}
	return p, nil
}

func served(payloadType uint8) bool {
	return payloadType <= PayloadSOL || PayloadOpenRequest <= payloadType && payloadType <= PayloadRAKP4
}

// inPlace reports whether a packet of this type may be where it is, in a session or outside one.
func inPlace(p Packet) bool {
	return p.Type == PayloadIPMI || (p.SessionID != 0) == (p.Type == PayloadSOL)
}

func (p Packet) protected() bool { return p.protection.encrypted || p.protection.authenticated }

// writable reports whether Encode or Seal may write the packet, apart from its session id and sequence number, on which the
// two differ. A packet that was read with protection is refused, since its payload is still as it was on the wire.
func (p Packet) writable() bool {
	return !p.protected() && served(p.Type) && inPlace(p) && len(p.Payload) != 0 &&
		rmcpSize+headerSize+len(p.Payload) <= maxDatagram
}

// integrityTrailer returns the bytes between an authenticated payload of n bytes and its code: padding, the length of the
// padding, and the next header. The padding brings the length up to the code to a multiple of four.
func integrityTrailer(n int) []byte {
	pad := -(headerSize + n + 2) & 3
	return append(bytes.Repeat([]byte{0xff}, pad), byte(pad), nextHeader)
}

// appendPacket writes the headers and the payload. It neither encrypts nor adds a code.
func appendPacket(b []byte, p Packet) []byte {
	kind := p.Type
	if p.protection.encrypted {
		kind |= 0x80
	}
	if p.protection.authenticated {
		kind |= 0x40
	}
	b = append(b, rmcpVersion, 0, 0xff, classIPMI, formatRMCPPlus, kind)
	b = binary.LittleEndian.AppendUint32(b, p.SessionID)
	b = binary.LittleEndian.AppendUint32(b, p.Sequence)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(p.Payload)&0xffff))
	return append(b, p.Payload...)
}

// Encode writes a datagram outside a session. It returns ErrValue for a packet of a session, which only Cipher.Seal can write,
// for an empty payload, and for a datagram longer than 65507 bytes, the most that UDP carries over IPv4.
func Encode(d Datagram) ([]byte, error) {
	// The enterprise number that follows the RMCP header is ASFEnterprise.
	asf := func(kind, tag, length byte) []byte {
		return []byte{rmcpVersion, 0, 0xff, classASF, 0, 0, 0x11, 0xbe, kind, tag, 0, length}
	}
	switch d := d.(type) {
	case Ping:
		return asf(asfPing, d.Tag, 0), nil
	case Pong:
		b := asf(asfPong, d.Tag, 16)
		b = binary.BigEndian.AppendUint32(b, d.Enterprise)
		b = binary.BigEndian.AppendUint32(b, d.OEM)
		return append(b, d.Entities, d.Interactions, 0, 0, 0, 0, 0, 0), nil
	case Legacy:
		if len(d.Payload) == 0 || len(d.Payload) > 0xff {
			return nil, ErrValue
		}
		b := append([]byte{rmcpVersion, 0, 0xff, classIPMI}, make([]byte, 9)...)
		return append(append(b, byte(len(d.Payload)&0xff)), d.Payload...), nil
	case Packet:
		if d.SessionID != 0 || d.Sequence != 0 || !d.writable() {
			return nil, ErrValue
		}
		return appendPacket(nil, d), nil
	}
	return nil, ErrValue
}
