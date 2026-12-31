// SPDX-License-Identifier: BSD-3-Clause

package rmcp

import (
	"bytes"
	"encoding/binary"
	"slices"
	"strings"

	"github.com/sineferro/libhootl/ipmi"
)

// Status is the status code in a message of a session setup.
type Status uint8

// The status codes.
const (
	StatusOK                       Status = 0x00
	StatusNoResources              Status = 0x01
	StatusInvalidSessionID         Status = 0x02
	StatusInvalidPayloadType       Status = 0x03
	StatusInvalidAuthentication    Status = 0x04
	StatusInvalidIntegrity         Status = 0x05
	StatusNoMatchingAuthentication Status = 0x06
	StatusNoMatchingIntegrity      Status = 0x07
	StatusInactiveSessionID        Status = 0x08
	StatusInvalidRole              Status = 0x09
	StatusUnauthorizedRole         Status = 0x0a
	StatusNoResourcesAtRole        Status = 0x0b
	StatusInvalidNameLength        Status = 0x0c
	StatusUnauthorizedName         Status = 0x0d
	StatusUnauthorizedGUID         Status = 0x0e
	StatusInvalidCheckValue        Status = 0x0f
	StatusInvalidConfidentiality   Status = 0x10
	StatusNoSuiteMatch             Status = 0x11
	StatusIllegalParameter         Status = 0x12
)

// Role is the byte of RAKP Message 1 that asks for a privilege level. A reader must keep the reserved bits too, because the
// authentication codes cover the whole byte.
type Role uint8

// Privilege returns the privilege level asked for.
func (r Role) Privilege() ipmi.Privilege { return ipmi.Privilege(r & 0x0f) }

// NameOnly reports whether the managed system is to look up the user by name alone. Otherwise it looks for a user with this
// name and this privilege level.
func (r Role) NameOnly() bool { return r&0x10 != 0 }

// OpenRequest is the RMCP+ Open Session Request, the first message of a session setup.
type OpenRequest struct {
	Tag uint8
	// Privilege may be zero, which asks for the highest level that the proposed algorithms allow.
	Privilege ipmi.Privilege
	ConsoleID uint32
	// The algorithms that the console proposes, by kind. If a kind has none, the managed system chooses.
	Authentication  []Authentication
	Integrity       []Integrity
	Confidentiality []Confidentiality
}

// ParseOpenRequest reads the payload of a PayloadOpenRequest.
func ParseOpenRequest(b []byte) (OpenRequest, error) {
	if len(b) < 8 {
		return OpenRequest{}, malformed("short request")
	}
	m := OpenRequest{Tag: b[0], Privilege: ipmi.Privilege(b[1] & 0x0f), ConsoleID: binary.LittleEndian.Uint32(b[4:])}
	rest := b[8:]
	var err error
	if m.Authentication, rest, err = parseProposals[Authentication](rest, payloadAuthentication); err != nil {
		return OpenRequest{}, err
	}
	if m.Integrity, rest, err = parseProposals[Integrity](rest, payloadIntegrity); err != nil {
		return OpenRequest{}, err
	}
	if m.Confidentiality, rest, err = parseProposals[Confidentiality](rest, payloadConfidentiality); err != nil {
		return OpenRequest{}, err
	}
	if len(rest) != 0 {
		return OpenRequest{}, malformed("bytes after the proposals")
	}
	return m, nil
}

// The first byte of a proposal, which tells the kind of algorithm.
const (
	payloadAuthentication = iota
	payloadIntegrity
	payloadConfidentiality
)

const (
	maxName    = 16
	algoRecord = 8 // the bytes of a proposal: kind, 2 reserved, length, algorithm, 3 reserved
)

// parseProposals reads the proposals of one kind from the start of b, and returns the bytes after them. A proposal of length
// zero leaves the choice to the managed system. It must be the only one of its kind.
func parseProposals[A ~uint8](b []byte, kind byte) (all []A, rest []byte, err error) {
	n, open := 0, false
	for ; len(b) >= algoRecord && b[0] == kind; n++ {
		switch {
		case open || n > 0 && b[3] == 0:
			return nil, nil, malformed("open proposal beside another")
		case b[3] == 0:
			open = true
		case b[3] == algoRecord:
			all = append(all, A(b[4]&0x3f))
		default:
			return nil, nil, malformed("proposal length")
		}
		b = b[algoRecord:]
	}
	if n == 0 {
		return nil, nil, malformed("missing proposal")
	}
	return all, b, nil
}

func appendProposals[A ~uint8](b []byte, kind byte, all []A) ([]byte, error) {
	if len(all) == 0 {
		return append(b, kind, 0, 0, 0, 0, 0, 0, 0), nil
	}
	for _, a := range all {
		if a > 0x3f {
			return nil, ErrValue
		}
		b = append(b, kind, 0, 0, algoRecord, byte(a), 0, 0, 0)
	}
	return b, nil
}

// MarshalBinary writes the payload.
func (m OpenRequest) MarshalBinary() ([]byte, error) {
	if m.Privilege > 0x0f {
		return nil, ErrValue
	}
	b := binary.LittleEndian.AppendUint32([]byte{m.Tag, byte(m.Privilege), 0, 0}, m.ConsoleID)
	b, err := appendProposals(b, payloadAuthentication, m.Authentication)
	if err != nil {
		return nil, err
	}
	if b, err = appendProposals(b, payloadIntegrity, m.Integrity); err != nil {
		return nil, err
	}
	return appendProposals(b, payloadConfidentiality, m.Confidentiality)
}

// OpenResponse is the RMCP+ Open Session Response. If Status is not StatusOK, only Tag, Status and ConsoleID are read and
// written.
type OpenResponse struct {
	Tag                 uint8
	Status              Status
	Privilege           ipmi.Privilege
	ConsoleID, SystemID uint32
	Authentication      Authentication
	Integrity           Integrity
	Confidentiality     Confidentiality
}

// ParseOpenResponse reads the payload of a PayloadOpenResponse. Some managed systems send a whole message with an error status;
// everything after ConsoleID is then ignored.
func ParseOpenResponse(b []byte) (OpenResponse, error) {
	if len(b) < 8 {
		return OpenResponse{}, malformed("short response")
	}
	m := OpenResponse{Tag: b[0], Status: Status(b[1]), ConsoleID: binary.LittleEndian.Uint32(b[4:])}
	if m.Status != StatusOK {
		return m, nil
	}
	const length = 8 + 4 + 3*algoRecord
	if len(b) != length || b[12] != payloadAuthentication || b[20] != payloadIntegrity || b[28] != payloadConfidentiality ||
		b[15] != algoRecord || b[23] != algoRecord || b[31] != algoRecord {
		return OpenResponse{}, malformed("response algorithms")
	}
	m.Privilege, m.SystemID = ipmi.Privilege(b[2]&0x0f), binary.LittleEndian.Uint32(b[8:])
	if m.SystemID == 0 {
		return OpenResponse{}, malformed("null session id")
	}
	m.Authentication = Authentication(b[16] & 0x3f)
	m.Integrity = Integrity(b[24] & 0x3f)
	m.Confidentiality = Confidentiality(b[32] & 0x3f)
	return m, nil
}

// head writes the first 8 bytes, which are alike in every RAKP message and in the Open Session Response: tag, status, 2 reserved
// bytes and a session id.
func head(tag uint8, s Status, id uint32) []byte {
	return binary.LittleEndian.AppendUint32([]byte{tag, byte(s), 0, 0}, id)
}

// MarshalBinary writes the payload.
func (m OpenResponse) MarshalBinary() ([]byte, error) {
	if m.Status != StatusOK {
		return head(m.Tag, m.Status, m.ConsoleID), nil
	}
	if m.SystemID == 0 || m.Privilege > 0x0f {
		return nil, ErrValue
	}
	b := head(m.Tag, m.Status, m.ConsoleID)
	b[2] = byte(m.Privilege)
	b = binary.LittleEndian.AppendUint32(b, m.SystemID)
	b, err := appendProposals(b, payloadAuthentication, []Authentication{m.Authentication})
	if err != nil {
		return nil, err
	}
	if b, err = appendProposals(b, payloadIntegrity, []Integrity{m.Integrity}); err != nil {
		return nil, err
	}
	return appendProposals(b, payloadConfidentiality, []Confidentiality{m.Confidentiality})
}

// RAKP1 is RAKP Message 1, in which the console names the user.
type RAKP1 struct {
	Tag           uint8
	SystemID      uint32
	ConsoleRandom [16]byte
	Role          Role
	User          string
}

// ParseRAKP1 reads the payload of a PayloadRAKP1.
//
// It returns ErrNameLength if the user name is longer than 16 bytes, if bytes follow the name, or if the name holds a zero byte,
// which means that it was padded. The message is returned too, without the name, so that the caller can answer with
// StatusInvalidNameLength.
func ParseRAKP1(b []byte) (RAKP1, error) {
	const fixed = 28
	if len(b) < fixed || len(b)-fixed < int(b[27]) {
		return RAKP1{}, malformed("RAKP 1 length")
	}
	m := RAKP1{Tag: b[0], SystemID: binary.LittleEndian.Uint32(b[4:]), ConsoleRandom: [16]byte(b[8:]), Role: Role(b[24])}
	if b[27] > maxName || len(b)-fixed > int(b[27]) || bytes.IndexByte(b[fixed:], 0) >= 0 {
		return m, ErrNameLength
	}
	m.User = string(b[fixed:])
	return m, nil
}

// MarshalBinary writes the payload.
func (m RAKP1) MarshalBinary() ([]byte, error) {
	if len(m.User) > maxName {
		return nil, ErrNameLength
	}
	if strings.Contains(m.User, "\x00") {
		return nil, ErrValue
	}
	b := append(head(m.Tag, StatusOK, m.SystemID), m.ConsoleRandom[:]...)
	return append(append(b, byte(m.Role), 0, 0, byte(len(m.User)&0xff)), m.User...), nil
}

// RAKP2 is RAKP Message 2, the answer to RAKP1. If Status is not StatusOK, only Tag, Status and ConsoleID are read and written.
type RAKP2 struct {
	Tag                      uint8
	Status                   Status
	ConsoleID                uint32
	SystemRandom, SystemGUID [16]byte
	Code                     []byte
}

// ParseRAKP2 reads the payload of a PayloadRAKP2. Code is everything after the fixed fields, of any length, since the message
// does not tell the algorithm: Handshake.VerifyRAKP2 checks the length too. Code may share memory with b. If the status is an
// error, everything after ConsoleID is ignored.
func ParseRAKP2(b []byte) (RAKP2, error) {
	tag, status, id, rest, err := parseHead(b)
	if err != nil {
		return RAKP2{}, err
	}
	m := RAKP2{Tag: tag, Status: status, ConsoleID: id}
	if status != StatusOK {
		return m, nil
	}
	if len(rest) < 32 {
		return RAKP2{}, malformed("RAKP 2 length")
	}
	m.SystemRandom, m.SystemGUID, m.Code = [16]byte(rest), [16]byte(rest[16:]), rest[32:]
	return m, nil
}

// parseHead reads what head writes, and returns the bytes after it.
func parseHead(b []byte) (tag uint8, s Status, id uint32, rest []byte, err error) {
	if len(b) < 8 {
		return 0, 0, 0, nil, malformed("short RAKP message")
	}
	return b[0], Status(b[1]), binary.LittleEndian.Uint32(b[4:]), b[8:], nil
}

// MarshalBinary writes the payload.
func (m RAKP2) MarshalBinary() ([]byte, error) {
	b := head(m.Tag, m.Status, m.ConsoleID)
	if m.Status != StatusOK {
		return b, nil
	}
	return slices.Concat(b, m.SystemRandom[:], m.SystemGUID[:], m.Code), nil
}

// RAKP3 is RAKP Message 3, in which the console proves that it knows the password. If Status is not StatusOK, the console ends
// the setup, and only Tag, Status and SystemID are read and written.
type RAKP3 struct {
	Tag      uint8
	Status   Status
	SystemID uint32
	Code     []byte
}

// ParseRAKP3 reads the payload of a PayloadRAKP3. Code is everything after SystemID, and may share memory with b. If the status
// is an error, Code stays empty even if the console sent one.
func ParseRAKP3(b []byte) (RAKP3, error) {
	tag, status, id, rest, err := parseHead(b)
	if err != nil {
		return RAKP3{}, err
	}
	m := RAKP3{Tag: tag, Status: status, SystemID: id}
	if status == StatusOK {
		m.Code = rest
	}
	return m, nil
}

// MarshalBinary writes the payload.
func (m RAKP3) MarshalBinary() ([]byte, error) {
	b := head(m.Tag, m.Status, m.SystemID)
	if m.Status != StatusOK {
		return b, nil
	}
	return append(b, m.Code...), nil
}

// RAKP4 is RAKP Message 4, the answer to RAKP3 and the end of the setup. If Status is not StatusOK, only Tag, Status and
// ConsoleID are read and written.
type RAKP4 struct {
	Tag       uint8
	Status    Status
	ConsoleID uint32
	Code      []byte
}

// ParseRAKP4 reads the payload of a PayloadRAKP4. Code is everything after ConsoleID, and may share memory with b. If the status
// is an error, Code stays empty.
func ParseRAKP4(b []byte) (RAKP4, error) {
	tag, status, id, rest, err := parseHead(b)
	if err != nil {
		return RAKP4{}, err
	}
	m := RAKP4{Tag: tag, Status: status, ConsoleID: id}
	if status == StatusOK {
		m.Code = rest
	}
	return m, nil
}

// MarshalBinary writes the payload.
func (m RAKP4) MarshalBinary() ([]byte, error) {
	b := head(m.Tag, m.Status, m.ConsoleID)
	if m.Status != StatusOK {
		return b, nil
	}
	return append(b, m.Code...), nil
}
