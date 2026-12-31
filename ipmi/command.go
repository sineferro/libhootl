// SPDX-License-Identifier: BSD-3-Clause

package ipmi

import (
	"bytes"
	"slices"
)

// Network functions, as a request has them. That of the answer is one higher.
const (
	NetFnChassis   uint8 = 0x00
	NetFnSensor    uint8 = 0x04
	NetFnApp       uint8 = 0x06
	NetFnStorage   uint8 = 0x0a
	NetFnTransport uint8 = 0x0c
	// The commands of the group extensions, and those of the OEM groups, share their numbers: GroupOf says whose one is.
	NetFnGroup    uint8 = 0x2c
	NetFnOEMGroup uint8 = 0x2e
)

// The commands of NetFnApp by which a console opens and ends a session. The first three it may ask before it has one.
const (
	CommandSystemGUID                 uint8 = 0x37
	CommandAuthenticationCapabilities uint8 = 0x38
	CommandCipherSuites               uint8 = 0x54
	CommandSetPrivilege               uint8 = 0x3b
	CommandCloseSession               uint8 = 0x3c
)

// BodyRedfish is the defining body of a group extension whose commands hand out credentials for Redfish, which are for the
// system interface alone.
const BodyRedfish = 0x52

// Command names a command: its network function, as a request has it, and its number.
type Command struct{ NetFn, Number uint8 }

// Sessionless says whether a console may ask the command before it has a session of IPMI v2.0, so that it can need no level.
func (c Command) Sessionless() bool {
	return c.NetFn == NetFnApp &&
		(c.Number == CommandSystemGUID || c.Number == CommandAuthenticationCapabilities || c.Number == CommandCipherSuites)
}

// IsRequest says whether a network function is one that a request has: of six bits, and even.
func IsRequest(netFn uint8) bool { return netFn <= 0x3f && netFn&1 == 0 }

// GroupSize is how many bytes name a group under the network function: the code of a defining body or the number of a
// manufacturer, and none for a function that is of no groups.
func GroupSize(netFn uint8) int {
	switch netFn {
	case NetFnGroup:
		return 1
	case NetFnOEMGroup:
		return 3
	}
	return 0
}

// GroupOf is what the data of a request under the network function begins with to name whose command it is, as that of its answer
// does, none for a function that is of no groups. It is false for data too short to hold that.
func GroupOf(netFn uint8, data []byte) ([]byte, bool) {
	size := GroupSize(netFn)
	if len(data) < size {
		return nil, false
	}
	return data[:size], true
}

// Request is a request without its transport.
type Request struct {
	NetFn, LUN, Command uint8 // LUN is of two bits
	Data                []byte
}

// ParseRequest reads a request as a server's own interfaces to its controller carry it. Data shares memory with b.
func ParseRequest(b []byte) (Request, error) {
	if len(b) < 2 {
		return Request{}, ErrMalformed
	}
	return Request{NetFn: b[0] >> 2, LUN: b[0] & 3, Command: b[1], Data: b[2:]}, nil
}

// Bytes is the request as ParseRequest reads it: the network function and the LUN in one byte, the command, and the data.
func (r Request) Bytes() []byte { return append([]byte{r.NetFn<<2 | r.LUN&3, r.Command}, r.Data...) }

// Answer is an answer without its transport, and without what it repeats of its request.
type Answer struct {
	Completion uint8 // zero for a request that was carried out
	Data       []byte
}

// ParseAnswer reads the answer to r as a server's own interfaces carry it. It refuses with ErrMalformed one to another network
// function or command. It does not look at the LUN. Data shares memory with b.
func (r Request) ParseAnswer(b []byte) (Answer, error) {
	if len(b) < 3 || b[0]>>2 != r.NetFn+1 || b[1] != r.Command {
		return Answer{}, ErrMalformed
	}
	return Answer{b[2], b[3:]}, nil
}

// AnswerBytes is the answer to r as ParseAnswer reads it: r's own first two bytes, but for the network function, then the
// completion code and the data.
func (r Request) AnswerBytes(a Answer) []byte {
	return slices.Concat([]byte{(r.NetFn+1)<<2 | r.LUN&3, r.Command, a.Completion}, a.Data)
}

// Match is some of the requests of one command, told by what their data begins with and by how long it is.
type Match struct {
	NetFn, Command uint8
	// Group is what the data begins with to name the group whose command it is, as GroupOf has it; none for a network function
	// that is of no groups.
	Group []byte
	// Length is how many bytes follow the group, below zero for any.
	Length int
	// Data is what those bytes begin with.
	Data []byte
}

// Takes says whether a request is one of m's.
func (m Match) Takes(netFn, command uint8, data []byte) bool {
	rest, ours := bytes.CutPrefix(data, m.Group)
	return ours && netFn == m.NetFn && command == m.Command && bytes.HasPrefix(rest, m.Data) &&
		(m.Length < 0 || m.Length == len(rest))
}

// Covers says whether m takes every request that o does. Fewer than 256 of them take together all that one does only where
// one of them alone does: each names one value of a byte, or one length.
func (m Match) Covers(o Match) bool {
	return m.NetFn == o.NetFn && m.Command == o.Command && bytes.Equal(m.Group, o.Group) && bytes.HasPrefix(o.Data, m.Data) &&
		(m.Length < 0 || m.Length == o.Length)
}
