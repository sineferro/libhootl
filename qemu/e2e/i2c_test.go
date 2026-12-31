// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock/clocktest"
	"github.com/sineferro/libhootl/qemu/devices/i2c"
	"github.com/sineferro/libhootl/qemu/devices/inband"
)

// bus is the registers of a bus of the AST2600 that the firmware works a byte at a time.
type bus struct {
	m  *machine
	at uint64
}

func (m *machine) bus(n int) bus { return bus{m, 0x1e78a000 + 0x80*uint64(n+1)} }

// The registers of a bus, the bits of its status, and its commands.
const (
	busEnable    = 0x00
	busInterrupt = 0x0c
	busStatus    = 0x10
	busCommand   = 0x14
	busAddress   = 0x18
	busByte      = 0x20

	taken    = 1 << 0
	notTaken = 1 << 1
	received = 1 << 2
	stopped  = 1 << 4
	matched  = 1 << 7

	doStart    = 1 << 0
	doSend     = 1 << 1
	doGive     = 1 << 2 // as a target
	doReceive  = 1 << 3
	doLastByte = 1 << 4
	doStop     = 1 << 5
)

func (b bus) do(command uint32) (status uint32) {
	b.m.write32(b.at+busStatus, 0xffffffff)
	b.m.write32(b.at+busCommand, command)
	return b.m.read32(b.at + busStatus)
}

func (b bus) send(v byte, command uint32) bool {
	b.m.write32(b.at+busByte, uint32(v))
	return b.do(command|doSend)&(taken|notTaken) == taken
}

// transfer writes bytes to a part, and then reads n by a repeated start. It says how many of the bytes the part took, its
// address among them.
func (b bus) transfer(address byte, wrote []byte, n int) (read []byte, took int) {
	defer b.do(doStop)
	if !b.send(address<<1, doStart) {
		return nil, 0
	}
	for took = 1; took <= len(wrote); took++ {
		if !b.send(wrote[took-1], 0) {
			return nil, took
		}
	}
	if n > 0 && !b.send(address<<1|1, doStart) {
		return nil, 0
	}
	for i := range n {
		command := uint32(doReceive)
		if i == n-1 {
			command |= doLastByte
		}
		b.do(command)
		read = append(read, byte(b.m.read32(b.at+busByte)>>8))
	}
	return read, took
}

// parted is a controller with these parts on its bus 4, by their addresses.
func parted(t *testing.T, parts map[byte]i2c.Device) (b bus, conns map[byte]net.Conn) {
	t.Helper()
	var args []string
	paths := map[byte]string{}
	for address := range parts {
		paths[address] = socket(t)
		id := fmt.Sprintf("part%x", address)
		args = append(args, "-chardev", listening(id, paths[address]),
			"-device", fmt.Sprintf("i2c-extern,chardev=%s,bus=aspeed.i2c.bus.4,address=%#x", id, address))
	}
	m := controller(t, args...)
	conns = map[byte]net.Conn{}
	for address, part := range parts {
		conn := m.dial(paths[address])
		served := make(chan error, 1)
		go func() { served <- i2c.Serve(conn, part) }()
		t.Cleanup(func() {
			conn.Close()
			if err := <-served; errors.Is(err, i2c.ErrFrame) {
				t.Errorf("the part at %#x ended with %v", address, err)
			}
		})
		conns[address] = conn
	}
	b = m.bus(4)
	m.write32(b.at+busEnable, 1)
	m.write32(b.at+busInterrupt, taken|notTaken)
	return b, conns
}

func TestPartsOnABus(t *testing.T) {
	sensor, registers := i2c.NewSensor(), i2c.NewRegisters()
	sensor.Set(-3.5)
	eeprom, _ := i2c.NewEEPROM(256)
	eeprom.Set([]byte("board"))
	var file [256]byte
	file[0x10], file[0x11] = 0xab, 0xcd
	registers.Set(file)
	set := make(chan time.Time, 1)
	now := time.Date(2026, 12, 29, 23, 59, 58, 0, time.UTC)
	watch, _ := i2c.NewRTC("nct3018y", func() time.Time { return now }, func(at time.Time) { set <- at })
	const power = 0x40
	efuse, ok := i2c.NewPMBus("mp5990", 0, power)
	if !ok {
		t.Fatal("there is no such power part")
	}
	efuse.Set(i2c.PMBusState{On: true})
	large, _ := i2c.NewEEPROM(512)
	halves := large.Addresses()
	b, conns := parted(t, map[byte]i2c.Device{0x48: sensor, 0x50: eeprom, 0x52: halves[0], 0x53: halves[1], 0x60: registers,
		0x6f: watch, power: efuse})

	for _, c := range []struct {
		name    string
		address byte
		write   []byte
		n       int
		want    []byte
	}{
		{"a temperature", 0x48, []byte{0}, 2, []byte{0xfc, 0x80}},
		{"a limit", 0x48, []byte{3}, 2, []byte{80, 0}},
		{"a limit that is written", 0x48, []byte{3, 60, 0x80}, 0, nil},
		{"and read again", 0x48, []byte{3}, 2, []byte{60, 0x80}},
		{"an EEPROM", 0x50, []byte{0}, 6, []byte("board\xff")},
		{"a page that is written", 0x50, []byte{0x0e, 1, 2, 3}, 0, nil},
		{"and read, from where the write went round", 0x50, []byte{0x08}, 8, []byte{3, 0xff, 0xff, 0xff, 0xff, 0xff, 1, 2}},
		{"the upper half of an EEPROM of two addresses", 0x53, []byte{0, 7}, 0, nil},
		{"and read, from the lower half on", 0x52, []byte{0xff}, 2, []byte{0xff, 7}},
		{"a register file", 0x60, []byte{0x10}, 3, []byte{0xab, 0xcd, 0}},
		{"a clock", 0x6f, []byte{0}, 10, []byte{0x58, 0, 0x59, 0, 0x23, 0, 2, 0x29, 0x12, 0x26}},
		{"a clock that is set", 0x6f, []byte{7, 0x31, 0x12, 0x27}, 0, nil},
	} {
		got, took := b.transfer(c.address, c.write, c.n)
		if !bytes.Equal(got, c.want) || took != len(c.write)+1 {
			t.Errorf("%s: it took %d bytes and gave % x, want % x", c.name, took, got, c.want)
		}
	}
	if got, want := <-set, time.Date(2027, 12, 31, 23, 59, 58, 0, time.UTC); !got.Equal(want) {
		t.Errorf("the clock was set to %v, want %v", got, want)
	}

	// A part refuses a byte, and its address.
	if _, took := b.transfer(0x48, []byte{9}, 0); took != 1 {
		t.Errorf("a register that is not there: %d bytes were taken", took)
	}
	registers.SetSilent(true)
	if _, took := b.transfer(0x60, []byte{0}, 1); took != 0 {
		t.Errorf("a silent part took %d bytes", took)
	}

	// The status of a power part that is on, with its packet error code.
	const statusWord = 0x79
	got, _ := b.transfer(power, []byte{statusWord}, 3)
	if len(got) != 3 || i2c.PEC(0, append([]byte{power << 1, statusWord, power<<1 | 1}, got...)) != 0 {
		t.Errorf("a power part gives % x", got)
	}

	conns[0x48].Close()
	b.m.must("query-status", nil)
	if _, took := b.transfer(0x48, []byte{0}, 0); took != 0 {
		t.Errorf("a part that is gone took %d bytes", took)
	}
}

const (
	targetBus     = 8
	targetIRQ     = 110 + targetBus
	targetAddress = 0x10
)

// target is a controller whose firmware is a target on its bus 8, and the path of a socket at which another master is taken.
func target(t *testing.T) (b bus, path string) {
	t.Helper()
	path = socket(t)
	m := controller(t, "-chardev", listening("host", path),
		"-device", "i2c-extern-controller,chardev=host,bus=aspeed.i2c.bus.8,address=0x21")
	b = m.bus(targetBus)
	m.write32(b.at+busAddress, targetAddress)
	m.write32(b.at+busEnable, 1|2)
	m.write32(b.at+busInterrupt, 0x7fff)
	return b, path
}

// The SMBus commands of the SSIF's blocks.
const (
	ssifWrite      = 2
	ssifRead       = 3
	ssifWriteStart = 6
	ssifWriteEnd   = 8
	ssifBlock      = 32
)

// ssifFirmware is a controller's end of the SSIF, whose answers are the messages' by respond.
type ssifFirmware struct {
	bus
	wrote         []byte
	message, left []byte
	block         []byte // what the read under way is yet to be given
	number        byte
	reads         bool // the host has yet to refuse the last byte of a read
	messages      int
	took          func() // called when it has a whole message, or nil
}

func (f *ssifFirmware) handle() {
	status := f.m.read32(f.at + busStatus)
	f.m.write32(f.at+busStatus, status&^received)
	give := func() {
		b := byte(0xff)
		if len(f.block) > 0 {
			b, f.block = f.block[0], f.block[1:]
		}
		f.m.write32(f.at+busByte, uint32(b))
		f.m.write32(f.at+busCommand, doGive)
	}
	b := byte(f.m.read32(f.at+busByte) >> 8)
	if status&notTaken != 0 {
		f.reads = false
	}
	switch {
	case status&stopped != 0:
		if f.reads {
			f.m.t.Error("the host ends a read without refusing its last byte")
		}
		f.end()
	case status&(matched|received) == matched|received && b&1 != 0:
		f.block = f.next(f.wrote[0])
		f.wrote, f.reads = nil, true
		give()
	case status&(matched|received) == matched|received:
		f.wrote = nil
	case status&received != 0:
		f.wrote = append(f.wrote, b)
	case status&taken != 0:
		give()
	}
	if status&received != 0 {
		f.m.write32(f.at+busStatus, received) // the host goes on from here
	}
}

// end takes the block that a write left.
func (f *ssifFirmware) end() {
	w := f.wrote
	f.wrote = nil
	if len(w) < 2 {
		return
	}
	if w[0] == ssifWrite || w[0] == ssifWriteStart {
		f.message = nil
	}
	f.message = append(f.message, w[2:]...)
	if w[0] == ssifWrite || w[0] == ssifWriteEnd {
		f.left, f.number = respond(f.message), 0
		if f.messages++; f.took != nil {
			f.took()
		}
	}
}

// next is the block that a read of a kind gives, after its length.
func (f *ssifFirmware) next(kind byte) []byte {
	take := func(n int, head ...byte) []byte {
		n = min(n, len(f.left))
		out := append([]byte{byte(len(head) + n)}, append(head, f.left[:n]...)...)
		f.left = f.left[n:]
		return out
	}
	switch {
	case kind == ssifRead && len(f.left) <= ssifBlock:
		return take(ssifBlock)
	case kind == ssifRead:
		return take(30, 0, 1)
	case len(f.left) <= 31:
		return take(31, 0xff)
	}
	f.number++
	return take(31, f.number-1)
}

func TestSSIF(t *testing.T) {
	b, path := target(t)
	f := &ssifFirmware{bus: b}
	b.m.play(targetIRQ, f.handle)
	h := &inband.SSIF{Address: targetAddress, Dial: func(ctx context.Context) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", path)
	}}
	defer h.Close()
	for _, n := range []int{0, 29, 30, 62, 200} {
		message := append([]byte{0x18, 1}, bytes.Repeat([]byte{0x5a}, n)...)
		if got, err := h.Exchange(within(t), raw(message)); err != nil || !responded(got, message) {
			t.Errorf("a message of %d bytes is answered by %+v, %v", len(message), got, err)
		}
	}
}

// watchedBus is a connection to the bus that tells of each start to write before it is sent, and counts those refused.
type watchedBus struct {
	net.Conn
	starts  func(n int)
	n       int
	step    byte
	refused int
}

func (c *watchedBus) Write(b []byte) (int, error) {
	if c.step = b[0]; c.step == 'W' {
		c.n++
		c.starts(c.n)
	}
	return c.Conn.Write(b)
}

func (c *watchedBus) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err == nil && c.step == 'W' && b[0] != 0 {
		c.refused++
	}
	return n, err
}

// A controller that is not ready for the next block of its answer is left alone for a while, and then asked for that block.
func TestSSIFLaterBlockRefused(t *testing.T) {
	b, path := target(t)
	f, clk := &ssifFirmware{bus: b}, clocktest.NewSpy(time.Unix(0, 0))
	// A look whether the controller can be read, two blocks of the message, the first of the answer, and then the next.
	const next = 5
	watched := &watchedBus{Conn: b.m.dial(path), starts: func(n int) {
		if n == next {
			b.m.write32(b.at+busEnable, 1) // the firmware is not at its address
		}
	}}
	b.m.play(targetIRQ, f.handle)
	h := &inband.SSIF{Address: targetAddress, Clock: clk, Dial: func(context.Context) (net.Conn, error) { return watched, nil }}
	defer h.Close()
	message := append([]byte{0x18, 1}, bytes.Repeat([]byte{0x5a}, 62)...)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if got, err := h.Exchange(within(t), raw(message)); err != nil || !responded(got, message) {
			t.Errorf("the message is answered by %+v, %v", got, err)
		}
	}()
	clk.AwaitArms(t, 10*time.Millisecond, 1)
	if watched.refused != 1 {
		t.Errorf("the controller refused %d times before the host waited, want once", watched.refused)
	}
	b.m.write32(b.at+busEnable, 1|2)
	clk.Advance(10 * time.Millisecond)
	if <-done; f.messages != 1 {
		t.Errorf("the controller got the message %d times", f.messages)
	}
}

func TestSSIFRestart(t *testing.T) {
	b, path := target(t)
	f := &ssifFirmware{bus: b, took: func() { b.m.must("system_reset", nil) }}
	b.m.play(targetIRQ, f.handle)
	h := &inband.SSIF{Address: targetAddress, Monitor: b.m.Client, Dial: func(ctx context.Context) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", path)
	}}
	defer h.Close()
	_, err := h.Exchange(within(t), raw([]byte{0x18, 1}))
	if !errors.Is(err, inband.ErrRestarted) || f.messages != 1 {
		t.Errorf("Exchange = %v after %d messages, want ErrRestarted after 1", err, f.messages)
	}
}

func TestAnotherMasterOfABus(t *testing.T) {
	b, path := target(t)
	c := &i2c.Controller{Dial: func(context.Context) (net.Conn, error) { return b.m.dial(path), nil }}
	ctx := within(t)
	if ok, err := c.Start(ctx, 0x22, false); ok || err != nil {
		t.Errorf("an address that nobody has: %v, %v", ok, err)
	}
	if err := c.Stop(ctx); err != nil {
		t.Error(err)
	}
	// The emulator's step waits for the firmware, which here does nothing.
	c.Timeout = 50 * time.Millisecond
	if ok, err := c.Start(ctx, targetAddress, false); ok || !errors.Is(err, i2c.ErrSlow) {
		t.Errorf("a firmware that does not answer: %v, %v", ok, err)
	}
	if _, err := c.Read(ctx); !errors.Is(err, i2c.ErrLost) {
		t.Errorf("after that a read gives %v", err)
	}
}
