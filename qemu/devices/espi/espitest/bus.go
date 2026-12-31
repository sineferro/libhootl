// SPDX-License-Identifier: BSD-3-Clause

// Package espitest replaces QEMU in tests of programs that use package espi. A Bus is an emulated management controller with its
// firmware, as espi.Host sees it.
//
// Make one with NewBus, and have it Listen at the path where the program connects to QEMU. Then let the program change the
// server's power, and use Await with Up, Edges or Wires to see what arrives. Send and Access make requests of the firmware, and
// Answers has the messages that it was sent.
package espitest

import (
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"sync"
	"testing"
	"time"
)

// failsafe ends a test whose event never comes.
const failsafe = 30 * time.Second

const (
	enable, ready, busMaster = 1 << 0, 1 << 1, 1 << 2
	platformReset            = 1 << 1
	oob, flash               = 0, 1
	ofBMC                    = 1 << 11 // whose flash it is
)

// Bus is an emulated controller on an eSPI bus. Its firmware is ready for every channel that the host enables. It keeps its state
// from one connection to the next, as QEMU does.
type Bus struct {
	mu       sync.Mutex
	conn     net.Conn
	id, peer uint64
	released bool
	regs     map[uint16]uint32
	resets   uint32
	wires    map[byte]byte // levels, by group
	edges    []string
	sent     [2]uint32 // for the OOB channel and the flash channel, as in the next two
	taken    [2]uint32
	waiting  [2]bool
	answers  [][]byte
	asked    []byte // the firmware's request for the flash that has no answer yet, or nil
	number   uint32 // of the message with that request
	done     [][]byte
	more     chan struct{}
	deaf     bool // the firmware acknowledges no warning
	unready  bool
	full     bool   // the firmware has no buffer for an OOB packet
	held     []byte // the message that waits for one, or nil
	hellos   int
	told     int  // the messages of wires that the host sent
	mute     bool // the emulator says nothing
}

// NewBus returns a controller that has just started. To the host, a bus with another id is another QEMU.
func NewBus(id uint64) *Bus {
	return &Bus{id: id, regs: map[uint16]uint32{0x08: 0x030c000f, 0x10: 0x1131, 0x20: 0x3f00, 0x30: 0x130, 0x40: 0x31164,
		0x44: 0x4407}, resets: 1, wires: map[byte]byte{}, more: make(chan struct{})}
}

// Deaf makes the firmware stop acknowledging warnings of a reset.
func (b *Bus) Deaf() { b.mu.Lock(); b.deaf = true; b.mu.Unlock() }

// Mute makes the emulator stop sending anything, even its hello. It still receives.
func (b *Bus) Mute() { b.mu.Lock(); b.mute = true; b.mu.Unlock() }

// Unready makes the firmware not ready for any channel, until Ready or Restart.
func (b *Bus) Unready() { b.mu.Lock(); b.unready = true; b.mu.Unlock() }

// Fill leaves the firmware without a buffer for OOB packets, until Drain. The next packet waits, and the host is not told that
// it was taken.
func (b *Bus) Fill() { b.mu.Lock(); b.full = true; b.mu.Unlock() }

// Drain gives the firmware its buffers back.
func (b *Bus) Drain() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.full = false
	if b.held != nil {
		b.receive(b.held, 0)
	}
}

// Held reports whether a packet waits for a buffer of the firmware.
func (b *Bus) Held() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.held != nil }

// receive takes an OOB message, or throws it away if lost is 1. The caller holds the lock.
func (b *Bus) receive(body []byte, lost byte) {
	b.held = nil
	b.taken[oob]++
	if lost == 0 {
		b.answers = append(b.answers, body[4:])
	}
	b.send('K', append([]byte{2, lost}, body[:4]...))
	b.changed()
}

func (b *Bus) changed() {
	close(b.more)
	b.more = make(chan struct{})
}

// send writes a message. The caller holds the lock.
func (b *Bus) send(kind byte, body []byte) {
	if b.conn != nil && !b.mute {
		_, _ = b.conn.Write(append([]byte{kind, 0, byte(len(body)), byte(len(body) >> 8)}, body...)) //nolint:gosec // short
	}
}

func (b *Bus) tellState() {
	var out []byte
	level := uint32(0)
	if b.released {
		level = 1
	}
	out = binary.LittleEndian.AppendUint32(out, level)
	for _, r := range []uint16{0x08, 0x10, 0x20, 0x30, 0x40, 0x44} {
		v := b.regs[r]
		if r != 0x08 && r != 0x44 && v&enable != 0 && b.released && !b.unready {
			v |= ready
		}
		out = binary.LittleEndian.AppendUint32(out, v)
	}
	b.send('S', binary.LittleEndian.AppendUint32(out, b.resets))
}

// Serve runs the bus on one connection of the host until it ends. It fails t if the host breaks the protocol.
func (b *Bus) Serve(t testing.TB, conn net.Conn) {
	b.mu.Lock()
	b.conn = conn
	hello := binary.LittleEndian.AppendUint32(nil, 1)
	hello = binary.LittleEndian.AppendUint64(hello, b.id)
	hello = binary.LittleEndian.AppendUint64(hello, b.peer)
	hello = binary.LittleEndian.AppendUint32(hello, b.taken[oob])
	b.send('H', binary.LittleEndian.AppendUint32(hello, b.taken[flash]))
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if b.conn == conn { // the host may be on another by now
			b.conn = nil
		}
		b.changed()
		b.mu.Unlock()
		conn.Close()
	}()
	for {
		var h [4]byte
		if _, err := io.ReadFull(conn, h[:]); err != nil {
			return
		}
		body := make([]byte, binary.LittleEndian.Uint16(h[2:]))
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}
		b.mu.Lock()
		ok := b.met(h[0], body)
		b.changed()
		b.mu.Unlock()
		if !ok {
			t.Errorf("the host sent %c % x, which the protocol does not allow", h[0], body)
			return
		}
	}
}

// Listen serves the bus on a unix socket at path, one connection after the other, until t ends. A program can connect to it as to
// QEMU.
func (b *Bus) Listen(t testing.TB, path string) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var gs sync.WaitGroup
	gs.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			b.Serve(t, conn)
		}
	})
	t.Cleanup(func() { ln.Close(); b.Cut(); gs.Wait() })
}

// met handles a message, and returns false if the protocol does not allow it.
func (b *Bus) met(kind byte, body []byte) bool {
	switch kind {
	case 'H':
		b.hellos++
		peer := binary.LittleEndian.Uint64(body[4:])
		known := peer == b.peer && binary.LittleEndian.Uint64(body[12:]) == b.id
		b.peer = peer
		again := b.asked != nil && !known
		for c := range b.sent {
			if !known {
				b.sent[c], b.taken[c] = 0, 0
			} else if b.waiting[c] && binary.LittleEndian.Uint32(body[20+4*c:]) == b.sent[c]-1 {
				b.sent[c]--
				again = again || c == flash && b.asked != nil
			}
		}
		b.waiting, b.held = [2]bool{}, nil
		b.tellState()
		if again {
			b.ask()
		}
	case 'R':
		b.released = body[0] == 1
		b.tellState()
	case 'C':
		r, v := binary.LittleEndian.Uint16(body), binary.LittleEndian.Uint32(body[2:])
		masks := map[uint16]uint32{0x10: 0x7705, 0x20: 0x3f0001, 0x30: 0x701, 0x40: 0x7f1d}
		b.regs[r] = b.regs[r]&^masks[r] | v&masks[r]
		b.tellState()
	case 'V':
		b.told++
		for i := 0; i < len(body); i += 2 {
			b.wire(body[i], body[i+1])
		}
	case 'O':
		if b.held != nil || binary.LittleEndian.Uint32(body) != b.taken[oob]+1 {
			return false
		}
		if b.held = body; !b.full {
			b.receive(body, 0)
		}
	case 'F':
		if binary.LittleEndian.Uint32(body) != b.taken[flash]+1 || b.regs[0x40]&(enable|ofBMC) != enable {
			return false
		}
		b.taken[flash]++
		late := byte(1)
		if b.asked != nil && binary.LittleEndian.Uint32(body[4:]) == b.number {
			b.asked, late = nil, 0
			b.done = append(b.done, body[8:])
		}
		b.send('K', append([]byte{3, late}, body[:4]...))
	case 'K':
		c := int(body[0]) - 2
		if c != oob && c != flash || !b.waiting[c] || binary.LittleEndian.Uint32(body[2:]) != b.sent[c] {
			return false
		}
		b.waiting[c] = false
	default:
		return false
	}
	return true
}

// names has the wires by group, as Edges names them.
var names = map[byte][]string{2: {"S3", "S4", "S5"}, 3: {"SUS_STAT", "PLTRST", "OOB_RST_WARN"},
	7: {"HOST_RST_WARN", "SMIOUT", "NMIOUT"}, 0x41: {"SUS_WARN"}}

func (b *Bus) wire(group, data byte) {
	if group == 7 && b.wires[3]&platformReset == 0 {
		return
	}
	was := b.wires[group]
	now := was&^(data>>4) | data&(data>>4)
	b.wires[group] = now
	for i, name := range names[group] {
		if bit := byte(1) << i; (was^now)&bit != 0 {
			b.edges = append(b.edges, fmt.Sprintf("%s=%d", name, now>>i&1))
		}
	}
	switch {
	case group == 7 && (was^now)&1 != 0 && !b.deaf:
		b.send('V', []byte{6, 0x80 | now&1<<3})
	case group == 3 && was&^now&platformReset != 0:
		b.wires[7] = 0
		b.regs[0x10] = 0x1131
		b.tellState()
	}
}

// Cut ends the current connection, as if QEMU had ended.
func (b *Bus) Cut() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil {
		b.conn.Close()
	}
}

// Restart restarts the firmware, which is ready for all channels after that. The wires keep their levels.
func (b *Bus) Restart() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resets++
	b.unready = false
	b.asked = nil
	b.tellState()
	if b.held != nil {
		b.receive(b.held, 1)
	}
	b.changed()
}

// Ready makes the firmware ready for every channel that the host enables.
func (b *Bus) Ready() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.unready = false
	b.tellState()
}

// Waiting reports whether the host has not yet received the last OOB packet of the firmware.
func (b *Bus) Waiting() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.waiting[oob]
}

// Send sends an OOB packet from the firmware, after the host has received the last one. The first byte of packet is the cycle
// type.
func (b *Bus) Send(t testing.TB, packet []byte) {
	t.Helper()
	b.Await(t, "the packet before taken", func() bool { return !b.Waiting() })
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent[oob]++
	b.waiting[oob] = true
	b.send('O', append(binary.LittleEndian.AppendUint32(nil, b.sent[oob]), packet...))
}

// ask sends the firmware's request for the flash. The caller holds the lock.
func (b *Bus) ask() {
	b.sent[flash]++
	b.waiting[flash] = true
	b.number = b.sent[flash]
	b.send('F', append(binary.LittleEndian.AppendUint32(nil, b.number), append(make([]byte, 4), b.asked...)...))
}

// Ask sends a request of the firmware for the host's flash, and does not wait for the answer. The first byte of packet is the
// cycle type. Do not call Ask while Asking returns true. If the connection ends first, the next one gets the request again.
func (b *Bus) Ask(packet []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = packet
	b.ask()
}

// Asking reports whether the last request for the flash has no answer yet.
func (b *Bus) Asking() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.asked != nil
}

// Done returns all answers to requests for the flash so far. Each begins with its cycle type.
func (b *Bus) Done() [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.done)
}

// Access sends a request for the flash as Ask does, waits, and returns the answer.
func (b *Bus) Access(t testing.TB, packet []byte) []byte {
	t.Helper()
	n := len(b.Done())
	b.Ask(packet)
	b.Await(t, "a completion", func() bool { return len(b.Done()) > n })
	return b.Done()[n]
}

// Raw sends a message without any check, to break the protocol on purpose.
func (b *Bus) Raw(kind byte, body []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.send(kind, body)
}

// Await waits until done returns true, and calls it again after each change on the bus. After 30 seconds it fails t, and what
// says what was awaited.
func (b *Bus) Await(t testing.TB, what string, done func() bool) {
	t.Helper()
	failed := time.After(failsafe)
	for {
		b.mu.Lock()
		more := b.more
		b.mu.Unlock()
		if done() {
			return
		}
		select {
		case <-more:
		case <-failed:
			t.Fatalf("the bus never showed %s: it had %v", what, b.Edges())
		}
	}
}

// Edges returns all changes of the host's wires so far, in order, such as "PLTRST=1".
func (b *Bus) Edges() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.edges)
}

// Clear makes Edges start again from nothing.
func (b *Bus) Clear() { b.mu.Lock(); b.edges = nil; b.mu.Unlock() }

// Wires returns the levels of the host's wires. The key is the index of their group on the bus.
func (b *Bus) Wires() map[byte]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return maps.Clone(b.wires)
}

// Answers returns all OOB packets that the host has sent. Each begins with its cycle type.
func (b *Bus) Answers() [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.answers)
}

// Register returns the value of a configuration register of the bus.
func (b *Bus) Register(r uint16) uint32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.regs[r]
}

// Hellos returns how often the host has connected.
func (b *Bus) Hellos() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hellos
}

// Told returns how many messages with wires the host has sent.
func (b *Bus) Told() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.told
}

// Up reports whether the wires show a server that is on and not in reset.
func (b *Bus) Up() bool {
	w := b.Wires()
	return w[2] == 7 && w[3]&3 == 3
}
