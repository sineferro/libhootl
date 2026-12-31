// SPDX-License-Identifier: BSD-3-Clause

package iblink

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

var be = binary.BigEndian

const (
	// Version is that of the format. What an older reader would take for something else needs the next one, and
	// testdata/datagrams.txt needs an example of all that is new.
	Version = 0
	// MaxSize is the length of the longest datagram.
	MaxSize = maxWords*4 + senderSize

	// Permissive is the LID of whoever is at the other end of the link.
	Permissive = 0xffff
	// Multicast is the first LID of a group.
	Multicast = 0xc000

	// MADSize is the length of a management datagram.
	MADSize = 256

	// NoLimit is the total of a Credit where nothing is held back.
	NoLimit = math.MaxUint64
)

// The sizes of a datagram's parts, and what the local header says of the next one.
const (
	localSize   = 8
	globalSize  = 40
	baseSize    = 12
	checkSize   = 4
	senderSize  = 8
	commandSize = 4
	totalSize   = 8
	madAt       = baseSize + 8 // in a body, behind the header of unreliable datagrams

	maxWords = 2047 // for which the local header has 11 bits

	isCommand = 0
	isBase    = 2
	isGlobal  = 3

	managementLane = 15
	lastManager    = 1 // of the queue pairs
	pairMask       = 1<<24 - 1
	flowMask       = 1<<20 - 1
)

// Room is what has to be free before the body of a packet, and Behind after it: see Wrap.
const (
	Room   = localSize + globalSize
	Behind = checkSize + senderSize
)

// ErrPacket is of a datagram that is neither a packet nor a command.
var ErrPacket = errors.New("iblink: a datagram is no packet of InfiniBand")

// VersionError is of a datagram in another version of the format than Version, and is that version.
type VersionError byte

func (e VersionError) Error() string {
	return fmt.Sprintf("iblink: a datagram is not of version %d of the format, but of version %d", Version, byte(e))
}

// IsGroup tells if a LID is a group's.
func IsGroup(lid uint16) bool { return lid >= Multicast && lid != Permissive }

// Command is one of the link.
type Command uint32

// The commands. A card sends Connect, Disconnect and Waits, and a switch the others.
const (
	Connect Command = 1 + iota
	ConnectAck
	Disconnect
	DisconnectAck
	Shutdown
	Waits
	Credit
)

// Local is what the local header says.
type Local struct {
	To, From uint16 // LIDs
	Level    byte   // of service, below 16
	Managed  bool   // on the lane for the management of the subnet
}

func (l *Local) put(b []byte, next byte, size int) {
	be.PutUint16(b, l.To)
	if b[2] = Version; l.Managed {
		b[2] |= managementLane << 4
	}
	b[3] = l.Level<<4 | next
	be.PutUint16(b[4:], l.From)
	be.PutUint16(b[6:], uint16(size/4))
}

// GID is the address of a port or a group.
type GID = [16]byte

// Global is what the global header says.
type Global struct {
	From, To    GID
	Class, Hops byte
	Flow        uint32 // of 20 bits
}

func (g *Global) put(b []byte, size int) {
	const version, nextIsBase = 6, 0x1b
	be.PutUint32(b, version<<28|uint32(g.Class)<<20|g.Flow&flowMask)
	be.PutUint16(b[4:], uint16(size))
	b[6], b[7] = nextIsBase, g.Hops
	copy(b[8:], g.From[:])
	copy(b[24:], g.To[:])
}

// Wrap makes a datagram of a packet, without copying it. The packet's body, which is all from its base transport header on, is
// what b has from Room on. It has a multiple of 4 bytes, and no more than MaxSize has room for. What b has before it is
// overwritten, and unless b has Behind bytes of capacity left, the result is a copy. There is a global header if g is not nil.
func Wrap(b []byte, l Local, g *Global, sender uint64) []byte {
	at, next := Room-localSize, byte(isBase)
	if g != nil {
		at, next = 0, isGlobal
		g.put(b[localSize:], len(b)-Room+checkSize)
	}
	l.put(b[at:], next, len(b)-at+checkSize)
	return be.AppendUint64(append(b, 0, 0, 0, 0), sender)[at:]
}

// Management is a packet with a management datagram, for the queue pair 0 or 1 and from the same of the sender. It has
// MADSize bytes, and a shorter one is followed by zeros.
func Management(to, from uint16, pair uint32, mad []byte, sender uint64) []byte {
	const (
		sendOnly   = 0x64 // of an unreliable datagram
		everybody  = 0xffff
		generalKey = 0x80010000 // the Q_Key that pair 1 has everywhere
	)
	b := make([]byte, Room+madAt+MADSize, Room+madAt+MADSize+Behind)
	body := b[Room:]
	body[0] = sendOnly
	be.PutUint16(body[2:], everybody)
	be.PutUint32(body[4:], pair)
	if pair != 0 {
		be.PutUint32(body[baseSize:], generalKey)
	}
	be.PutUint32(body[baseSize+4:], pair)
	copy(body[madAt:], mad)
	return Wrap(b, Local{To: to, From: from, Managed: pair == 0}, nil, sender)
}

// Link is the datagram of a command without a total: any but Waits and Credit.
func Link(c Command, sender uint64) []byte { return command(c, nil, sender) }

// Total is the datagram of Waits or Credit, which have a total.
func Total(c Command, total, sender uint64) []byte {
	return command(c, be.AppendUint64(nil, total), sender)
}

func command(c Command, total []byte, sender uint64) []byte {
	size := localSize + commandSize + len(total)
	b := make([]byte, localSize, size+senderSize)
	(&Local{To: Permissive, From: Permissive}).put(b, isCommand, size)
	return be.AppendUint64(append(be.AppendUint32(b, uint32(c)), total...), sender)
}

// Size is how many bytes a packet counts whose body has so many, if it is for a queue pair above 1.
func Size(global bool, body int) uint64 {
	if global {
		body += globalSize
	}
	return uint64(localSize + body + checkSize)
}

// Counted is how many bytes a datagram counts that Parse takes, or that this package made. It is 0 for management and commands.
func Counted(datagram []byte) uint64 {
	at := localSize
	switch datagram[3] & 3 {
	case isCommand:
		return 0
	case isGlobal:
		at += globalSize
	}
	if be.Uint32(datagram[at+4:])&pairMask <= lastManager {
		return 0
	}
	return uint64(len(datagram) - senderSize)
}

// Packet is what a datagram says. Its slices are parts of the datagram.
type Packet struct {
	Sender  uint64  // the GUID of the port that sent it
	Command Command // or 0. A command has only this, its Total and its Local beside the sender
	Total   uint64  // of Waits and Credit

	Local
	Words  int    // of 4 bytes, as a port's counters have them: the length in the local header
	Header []byte // the global one as it came, or nil
	Key    uint16 // the P_Key
	Pair   uint32 // the queue pair that it is for
	Body   []byte // from the base transport header on, with the padding. It has 12 bytes at least
}

// Parse reads a datagram. It fails with a VersionError for one of another version, and else with ErrPacket.
func Parse(datagram []byte) (Packet, error) {
	size := len(datagram) - senderSize
	if size < localSize+commandSize {
		return Packet{}, ErrPacket
	}
	b := datagram[:size]
	if v := b[2] & 0xf; v != Version { // before all else, as in another version nobody knows what the rest is
		return Packet{}, VersionError(v)
	}
	p := Packet{
		Sender: be.Uint64(datagram[size:]),
		Local:  Local{To: be.Uint16(b), From: be.Uint16(b[4:]), Level: b[3] >> 4, Managed: b[2]>>4 == managementLane},
		Words:  int(be.Uint16(b[6:]) & maxWords),
	}
	if 4*p.Words != size {
		return Packet{}, ErrPacket
	}
	rest := b[localSize:]
	switch b[3] & 3 {
	case isCommand:
		p.Command, rest = Command(be.Uint32(rest)), rest[commandSize:]
		if p.Command == Waits || p.Command == Credit {
			if len(rest) != totalSize {
				return Packet{}, ErrPacket
			}
			p.Total = be.Uint64(rest)
			return p, nil
		}
		if len(rest) != 0 || p.Command < Connect || p.Command > Shutdown {
			return Packet{}, ErrPacket
		}
		return p, nil
	case isBase:
	case isGlobal:
		if len(rest) < globalSize {
			return Packet{}, ErrPacket
		}
		p.Header, rest = rest[:globalSize], rest[globalSize:]
	default:
		return Packet{}, ErrPacket
	}
	if len(rest) < baseSize+checkSize {
		return Packet{}, ErrPacket
	}
	p.Body = rest[:len(rest)-checkSize]
	p.Key, p.Pair = be.Uint16(p.Body[2:]), be.Uint32(p.Body[4:])&pairMask
	return p, nil
}

// Global reads the global header. It is nil if there is none.
func (p *Packet) Global() *Global {
	h := p.Header
	if h == nil {
		return nil
	}
	word := be.Uint32(h)
	return &Global{From: GID(h[8:]), To: GID(h[24:]), Class: byte(word >> 20), Hops: h[7], Flow: word & flowMask}
}

// MAD is the management datagram of a packet for the queue pair 0 or 1, and the pair that it is from. It is nil if there is
// none.
func (p *Packet) MAD() (mad []byte, from uint32) {
	if p.Pair > lastManager || len(p.Body) != madAt+MADSize {
		return nil, 0
	}
	return p.Body[madAt:], be.Uint32(p.Body[baseSize+4:]) & pairMask
}
