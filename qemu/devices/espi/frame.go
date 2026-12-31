// SPDX-License-Identifier: BSD-3-Clause

package espi

import (
	"encoding/binary"
	"errors"
	"io"
)

// The version of the protocol, and the types of its messages.
const (
	version = 1

	typeHello  = 'H'
	typeState  = 'S'
	typeReset  = 'R'
	typeConfig = 'C'
	typeWires  = 'V'
	typeOOB    = 'O'
	typeFlash  = 'F'
	typeTaken  = 'K'
)

const (
	headerSize = 4
	helloSize  = 28
	stateSize  = 32
	takenSize  = 6
	maxWires   = 128
	// An OOB message is a number of 4 bytes and a packet. The packet has a header of 3 bytes and 3 to 265 bytes of data.
	minOOB, maxOOB = 10, 272
	// A flash message is its number, the number of the request that it completes, and a packet. The packet has a header of 3
	// bytes, and up to 4 KiB of address and data.
	minFlash, maxFlash = 11, 11 + 4096
	maxPayload         = maxFlash
)

// ErrFrame means that the emulator sent a message that breaks the protocol. Serve can be called with another connection.
var ErrFrame = errors.New("espi: a message that the protocol does not allow")

// ErrVersion means that the emulator uses another version of the protocol, so that nothing is on the firmware's eSPI bus.
var ErrVersion = errors.New("espi: another version of the protocol")

// frame is one message: its type and its payload.
type frame struct {
	kind byte
	body []byte
}

func (f frame) append(b []byte) []byte {
	b = append(b, f.kind, 0)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(f.body))) //nolint:gosec // at most maxPayload
	return append(b, f.body...)
}

// readFrame reads the next message. It checks the size against the type before it reads the body. The error is io.EOF only if the
// stream ends before a message.
func readFrame(r io.Reader) (frame, error) {
	var h [headerSize]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return frame{}, err
	}
	n := int(binary.LittleEndian.Uint16(h[2:]))
	if h[1] != 0 || !sized(h[0], n) {
		return frame{}, ErrFrame
	}
	f := frame{h[0], make([]byte, n)}
	if _, err := io.ReadFull(r, f.body); err == io.EOF {
		return frame{}, io.ErrUnexpectedEOF // as the end is within the message
	} else if err != nil {
		return frame{}, err
	}
	return f, nil
}

func sized(kind byte, n int) bool {
	switch kind {
	case typeHello:
		return n >= 4 && n <= maxPayload // other versions may have another length, but begin with the version
	case typeState:
		return n == stateSize
	case typeWires:
		return n >= 2 && n <= maxWires && n%2 == 0
	case typeOOB:
		return n >= minOOB && n <= maxOOB
	case typeFlash:
		return n >= minFlash && n <= maxFlash
	case typeTaken:
		return n == takenSize
	}
	return false
}

// hello is the first message that each end sends.
type hello struct {
	version uint32
	id      uint64           // who sends it
	knows   uint64           // the id of the other end on the last connection
	taken   [channels]uint32 // the number of the last message received on each channel
}

func (h hello) frame() frame {
	b := binary.LittleEndian.AppendUint32(nil, h.version)
	b = binary.LittleEndian.AppendUint64(b, h.id)
	b = binary.LittleEndian.AppendUint64(b, h.knows)
	for _, n := range h.taken {
		b = binary.LittleEndian.AppendUint32(b, n)
	}
	return frame{typeHello, b}
}

func parseHello(b []byte) (hello, error) {
	switch {
	case binary.LittleEndian.Uint32(b) != version:
		return hello{}, ErrVersion
	case len(b) != helloSize:
		return hello{}, ErrFrame
	}
	h := hello{version: binary.LittleEndian.Uint32(b), id: binary.LittleEndian.Uint64(b[4:]),
		knows: binary.LittleEndian.Uint64(b[12:])}
	for i := range h.taken {
		h.taken[i] = binary.LittleEndian.Uint32(b[20+4*i:])
	}
	if h.id == 0 {
		return hello{}, ErrFrame
	}
	return h, nil
}

// state is the emulator's report of the bus: the configuration registers of the channels, and more.
type state struct {
	released    bool // the bus is not in reset
	peripheral  uint32
	wires       uint32
	oob         uint32
	flash       uint32
	controllers uint32 // changes when the firmware restarts or resets the eSPI controller
}

func parseState(b []byte) state {
	at := func(i int) uint32 { return binary.LittleEndian.Uint32(b[4*i:]) }
	return state{released: at(0)&1 != 0, peripheral: at(2), wires: at(3), oob: at(4), flash: at(5), controllers: at(7)}
}

func configure(offset uint16, value uint32) frame {
	b := binary.LittleEndian.AppendUint16(nil, offset)
	return frame{typeConfig, binary.LittleEndian.AppendUint32(b, value)}
}

// taken returns the acknowledgement of a message on channel c.
func taken(c channel, number uint32) frame {
	return frame{typeTaken, binary.LittleEndian.AppendUint32([]byte{c.code(), 0}, number)}
}
