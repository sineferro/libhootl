// SPDX-License-Identifier: BSD-3-Clause

package rmcp

// SOL is a packet of serial over LAN, which carries the characters of a host's serial console. Both directions use it.
type SOL struct {
	// Sequence is 1 to 15. It is 0 in a packet that asks for no acknowledgement.
	Sequence uint8
	// Acked is the sequence number of the packet that this one acknowledges, or 0. Accepted is how many characters of that
	// packet were taken.
	Acked, Accepted uint8
	// Status is a set of SOL bits. What a bit means depends on the direction, except for SOLNACK.
	Status uint8
	Data   []byte
}

// SOLNACK is the bit of SOL.Status that refuses packet Acked. Only its first Accepted characters were taken.
const SOLNACK uint8 = 1 << 6

// The bits of SOL.Status in a packet from the managed system.
const (
	SOLUnavailable  uint8 = 1 << 5 // the host takes no characters, for example because it is off
	SOLDeactivating uint8 = 1 << 4 // serial over LAN is being deactivated
	SOLOverrun      uint8 = 1 << 3 // characters were lost before those of this packet
)

// SOLFlushOutbound is a bit of SOL.Status in a packet from the remote console. It asks the managed system to drop the characters
// that it has not sent yet. The specification's other bits for this direction have no constant here: they ring, send a break,
// set the lines CTS, DCD and DSR, and drop the characters on their way to the host.
const SOLFlushOutbound uint8 = 1 << 0

const (
	solHeader = 4
	// MaxSOL is the largest SOL payload in bytes, and MaxSOLData the most characters in it.
	MaxSOL     = 0xff
	MaxSOLData = MaxSOL - solHeader
)

// ParseSOL reads the payload of a PayloadSOL. Data shares memory with b. Reserved bits of the two sequence numbers are ignored.
func ParseSOL(b []byte) (SOL, error) {
	if len(b) < solHeader {
		return SOL{}, malformed("SOL payload length")
	}
	return SOL{Sequence: b[0] & 0x0f, Acked: b[1] & 0x0f, Accepted: b[2], Status: b[3], Data: b[solHeader:]}, nil
}

// MarshalBinary writes the payload. It does not limit the length of Data.
func (p SOL) MarshalBinary() ([]byte, error) {
	if p.Sequence > 0x0f || p.Acked > 0x0f {
		return nil, ErrValue
	}
	return append([]byte{p.Sequence, p.Acked, p.Accepted, p.Status}, p.Data...), nil
}
