// SPDX-License-Identifier: BSD-3-Clause

package rmcp

// Message is an IPMI request or response, in the form that IPMI over LAN carries.
type Message struct {
	// To and ToLUN are the address and logical unit of the receiver, From and FromLUN those of the sender. A response has them
	// the other way round than its request.
	To, ToLUN     uint8
	From, FromLUN uint8
	// NetFn is the network function. It is even in a request, and one higher in the response.
	NetFn uint8
	// Sequence is a number that the requester chooses, 0 to 63. The response repeats it.
	Sequence uint8
	Command  uint8
	// Completion is the completion code of a response. It must be zero in a request.
	Completion uint8
	Data       []byte
}

// checksum returns the byte that brings the sum of b to zero, modulo 256. If b already ends in its checksum, the result is
// zero.
func checksum(b []byte) byte {
	var sum byte
	for _, c := range b {
		sum -= c
	}
	return sum
}

// ParseMessage reads a message and checks its two checksums. Data may share memory with b.
func ParseMessage(b []byte) (Message, error) {
	const header = 6 // the bytes before the data of a request
	if len(b) < header+1 {
		return Message{}, malformed("short message")
	}
	if checksum(b[:3]) != 0 || checksum(b[3:]) != 0 {
		return Message{}, malformed("checksum")
	}
	m := Message{To: b[0], ToLUN: b[1] & 3, NetFn: b[1] >> 2, From: b[3], FromLUN: b[4] & 3, Sequence: b[4] >> 2,
		Command: b[5], Data: b[header : len(b)-1]}
	if m.NetFn&1 != 0 {
		if len(m.Data) == 0 {
			return Message{}, malformed("response without a completion code")
		}
		m.Completion, m.Data = m.Data[0], m.Data[1:]
	}
	return m, nil
}

// MarshalBinary writes the message with its checksums. It returns ErrValue if a field is too large for its bits, or if a
// request has a completion code.
func (m Message) MarshalBinary() ([]byte, error) {
	response := m.NetFn&1 != 0
	if m.NetFn > 0x3f || m.Sequence > 0x3f || m.ToLUN > 3 || m.FromLUN > 3 || !response && m.Completion != 0 {
		return nil, ErrValue
	}
	b := []byte{m.To, m.NetFn<<2 | m.ToLUN}
	b = append(b, checksum(b), m.From, m.Sequence<<2|m.FromLUN, m.Command)
	if response {
		b = append(b, m.Completion)
	}
	b = append(b, m.Data...)
	return append(b, checksum(b[3:])), nil
}
