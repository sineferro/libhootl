// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sineferro/libhootl/qemu/devices/espi"
)

// The registers of the eSPI controller, with its interrupt and the bits that a firmware uses.
const (
	espiBase      = 0x1e6ee000
	espiControl   = espiBase + 0x000
	espiStatus    = espiBase + 0x008
	espiInterrupt = espiBase + 0x00c
	espiWireOn    = espiBase + 0x094 // which wires interrupt
	espiWires     = espiBase + 0x098
	espiWireBoth  = espiBase + 0x118 // those that do so at both edges
	espiWireMoved = espiBase + 0x11c
	espiOOBTook   = espiBase + 0x044
	espiOOBData   = espiBase + 0x048
	espiOOBSend   = espiBase + 0x054
	espiOOBOut    = espiBase + 0x058
	espiFlashTook = espiBase + 0x064
	espiFlashData = espiBase + 0x068
	espiFlashSend = espiBase + 0x074
	espiFlashOut  = espiBase + 0x078
	espiIRQ       = 42

	runs  = 1<<31 | 1<<30 | 1<<29 | 1<<28 // the channels of flash and OOB messages, each way
	ready = 1<<7 | 1<<4 | 1<<3 | 1<<1     // of each of the four channels

	wireEvent  = 1 << 8
	oobCame    = 1 << 4
	flashCame  = 1 << 6
	pending    = 1 << 31 // of a packet
	sleepWires = 1<<0 | 1<<1 | 1<<2
	susWire    = 1 << 4
	resetWire  = 1 << 5
	warnWire   = 1 << 8
	hostWires  = sleepWires | susWire | resetWire | warnWire
)

// espiFirmware is a controller whose firmware has its end of the eSPI bus ready, and a chipset on the bus.
type espiFirmware struct {
	*machine
	host *espi.Host
}

// complaints is a log that fails the test with each line.
func complaints(t *testing.T) *slog.Logger { return slog.New(slog.NewTextHandler(complaint{t}, nil)) }

type complaint struct{ t *testing.T }

func (c complaint) Write(b []byte) (int, error) {
	c.t.Errorf("the host says: %s", b)
	return len(b), nil
}

// serves runs the host, which QEMU must give no reason to complain. The end of the test may come within a message.
func serves(t *testing.T, host *espi.Host, conn net.Conn) {
	if err := host.Serve(conn); errors.Is(err, espi.ErrFrame) || errors.Is(err, espi.ErrVersion) {
		t.Errorf("the host ends with %v", err)
	}
}

func onESPI(t *testing.T, cfg espi.Config) *espiFirmware {
	t.Helper()
	path := socket(t)
	m := controller(t, "-chardev", listening("espi", path), "-device", "espi-extern,chardev=espi,target=/machine/soc/espi")
	m.write32(espiControl, runs)
	m.write32(espiControl, runs|ready)
	m.write32(espiWireOn, hostWires)
	m.write32(espiWireBoth, hostWires)
	cfg.Log = complaints(t)
	f := &espiFirmware{m, espi.New(cfg)}
	conn := m.dial(path)
	served := make(chan struct{})
	go func() {
		defer close(served)
		serves(t, f.host, conn)
	}()
	t.Cleanup(func() { conn.Close(); <-served })
	return f
}

// await takes interrupts until one of the kinds asked for has come.
func (f *espiFirmware) await(kind uint32) {
	f.t.Helper()
	f.write32(espiInterrupt, kind)
	if !f.interrupt(within(f.t), espiIRQ) {
		f.t.Fatalf("no interrupt of the kind %#x", kind)
	}
	f.write32(espiStatus, kind)
}

// awaitWires waits until the host's wires are at these levels, and those of moved have moved since the last call.
func (f *espiFirmware) awaitWires(levels, moved uint32) {
	f.t.Helper()
	for {
		f.write32(espiStatus, wireEvent) // first, so that a wire that moves from here on interrupts again
		now := f.read32(espiWireMoved)
		f.write32(espiWireMoved, now)
		moved &^= now
		if f.read32(espiWires)&hostWires == levels && moved == 0 {
			return
		}
		f.await(wireEvent)
	}
}

func TestWiresOfTheComputer(t *testing.T) {
	f := onESPI(t, espi.Config{})
	const up = sleepWires | susWire | resetWire
	settle := func(what string) {
		t.Helper()
		if !f.host.Settle(within(t)) {
			t.Errorf("%s: the wires do not show it", what)
		}
	}
	f.host.Set(espi.Computer{Power: espi.On})
	f.awaitWires(up, up)
	settle("on")
	// The controller acknowledges the warning itself.
	f.host.Set(espi.Computer{Power: espi.On, Resets: 1})
	f.awaitWires(up, warnWire|resetWire)
	settle("reset")
	if moved := f.read32(espiWireMoved); moved != 0 {
		t.Errorf("a reset moved the wires %#x too", moved)
	}
	f.host.Set(espi.Computer{Power: espi.Starting, Resets: 2})
	f.awaitWires(sleepWires|susWire, warnWire|resetWire)
	settle("held in reset")
	if moved := f.read32(espiWireMoved); moved != 0 {
		t.Errorf("a reset that holds moved the wires %#x too", moved)
	}
	f.host.Set(espi.Computer{Power: espi.On, Resets: 2})
	f.awaitWires(up, resetWire)
	settle("out of it")
	f.host.Set(espi.Computer{Power: espi.Off, Resets: 2})
	f.awaitWires(0, up|warnWire)
	settle("off")
	if got := f.host.Readied(); len(got) != 4 {
		t.Errorf("the firmware was ready for %q", got)
	}
}

// send sends a packet by a register of its bytes, and one of its header.
func (f *espiFirmware) send(out, control uint64, cycle, tag, length uint32, data []byte) {
	for _, b := range data {
		f.write32(out, uint32(b))
	}
	f.write32(control, pending|length<<12|tag<<8|cycle)
}

// take takes the packet that came: its cycle and tag, and its data.
func (f *espiFirmware) take(control, in uint64) (cycle, tag uint32, data []byte) {
	header := f.read32(control)
	if header&pending == 0 {
		f.t.Error("no packet came")
	}
	cycle, tag = header&0xff, header>>8&0xf
	if cycle != 0x06 && cycle != 0x0c {
		for range header >> 12 & 0xfff {
			data = append(data, byte(f.read32(in)))
		}
	}
	f.write32(control, pending)
	return cycle, tag, data
}

func TestAskingTheChipset(t *testing.T) {
	now := time.Date(2026, 12, 29, 13, 14, 15, 0, time.UTC) // a Tuesday
	f := onESPI(t, espi.Config{Temperature: func() (int, bool) { return 47, true }, Now: func() time.Time { return now }})
	const asker = 0x0f
	for command, want := range map[byte][]byte{
		1: {47},
		2: {1 << 1, 0x15, 0x14, 0x13, 3, 0x29, 0x12, 0x26},
	} {
		f.send(espiOOBOut, espiOOBSend, 0x21, 5, 4, []byte{0x02, command, 1, asker})
		f.await(oobCame)
		cycle, tag, data := f.take(espiOOBTook, espiOOBData)
		whole := append([]byte{asker &^ 1, command, byte(len(want) + 1), 0x03}, want...)
		if cycle != 0x21 || tag != 5 || !bytes.Equal(data, whole) {
			t.Errorf("command %d is answered by %#x %d % x, want % x", command, cycle, tag, data, whole)
		}
	}
}

func TestFlashOfTheChipset(t *testing.T) {
	const size = 1 << 20
	chip, err := os.OpenFile(filepath.Join(t.TempDir(), "chip"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer chip.Close()
	held := bytes.Repeat([]byte{0xff}, size)
	for i := range 1 << 16 {
		held[i] = byte(i * 7 >> 3)
	}
	if _, err := chip.WriteAt(held, 0); err != nil {
		t.Fatal(err)
	}
	f := onESPI(t, espi.Config{Flash: &espi.Flash{Chip: chip, Size: size}})
	// ask has the chipset do something at an address, and gives the cycle that ends it, with the data that came.
	ask := func(cycle, length, at uint32, data ...byte) (end uint32, got []byte) {
		t.Helper()
		f.send(espiFlashOut, espiFlashSend, cycle, 3, length,
			append([]byte{byte(at >> 24), byte(at >> 16), byte(at >> 8), byte(at)}, data...))
		for {
			f.await(flashCame)
			c, tag, part := f.take(espiFlashTook, espiFlashData)
			if tag != 3 {
				t.Errorf("the answer has the tag %d", tag)
			}
			got = append(got, part...)
			if c != 0x09 && c != 0x0b { // the first and the middle parts of the data
				return c, got
			}
		}
	}
	const read, write, erase, fine, failed = 0, 1, 2, 0x06, 0x0c
	if end, got := ask(read, 300, 0x1230); end != 0x0d || !bytes.Equal(got, held[0x1230:0x1230+300]) {
		t.Errorf("a read ends with %#x and %d bytes", end, len(got))
	}
	wrote := bytes.Repeat([]byte{0x5a}, 64)
	if end, _ := ask(write, 64, 0x2000, wrote...); end != fine {
		t.Errorf("a write ends with %#x", end)
	}
	for i := range wrote {
		held[0x2000+i] &= wrote[i]
	}
	if end, _ := ask(erase, 1, 0x3010); end != fine {
		t.Errorf("an erase ends with %#x", end)
	}
	copy(held[0x3000:0x4000], bytes.Repeat([]byte{0xff}, 0x1000))
	if end, _ := ask(read, 64, size-32); end != failed {
		t.Errorf("a read past the end ends with %#x", end)
	}
	if end, got := ask(read, 32, size-32); end != 0x0f || !bytes.Equal(got, held[size-32:]) {
		t.Errorf("a read of the last bytes ends with %#x and % x", end, got)
	}
	now := make([]byte, size)
	if _, err := chip.ReadAt(now, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(now, held) {
		t.Error("the chip does not hold what was written and erased")
	}
}

// What a connection left undone is done on the next: the wires follow what the computer became meanwhile.
func TestChipsetComesBack(t *testing.T) {
	path := socket(t)
	m := controller(t, "-chardev", listening("espi", path), "-device", "espi-extern,chardev=espi,target=/machine/soc/espi")
	m.write32(espiControl, runs)
	m.write32(espiControl, runs|ready)
	m.write32(espiWireOn, hostWires)
	m.write32(espiWireBoth, hostWires)
	host := espi.New(espi.Config{Log: complaints(t)})
	for i, c := range []espi.Computer{{Power: espi.On}, {Power: espi.Off}, {Power: espi.On, Resets: 3}} {
		host.Set(c)
		conn := m.dial(path)
		served := make(chan struct{})
		go func() {
			defer close(served)
			serves(t, host, conn)
		}()
		want := uint32(0)
		if c.Power == espi.On {
			want = sleepWires | susWire | resetWire
		}
		f := &espiFirmware{m, host}
		f.awaitWires(want, 0)
		if !host.Settle(within(t)) {
			t.Errorf("connection %d: the wires do not show the computer", i)
		}
		conn.Close()
		<-served
	}
}

// The registers hold one message. The next waits until the firmware has given that up.
func TestMessagesToTheFirmware(t *testing.T) {
	given := make(chan []byte, 1)
	f := onESPI(t, espi.Config{Answer: func(message []byte) ([]byte, bool) { given <- message; return nil, true }})
	first, second := []byte{0x0e, 0x30, 2, 0x03, 1}, bytes.Repeat([]byte{0x55}, 265)
	if err := f.host.Send(within(t), first); err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	go func() { sent <- f.host.Send(within(t), second) }()
	for _, want := range [][]byte{first, second} {
		f.await(oobCame)
		if cycle, tag, got := f.take(espiOOBTook, espiOOBData); cycle != 0x21 || tag != 0 || !bytes.Equal(got, want) {
			t.Errorf("the firmware gets %#x %d % x, want % x", cycle, tag, got, want)
		}
	}
	if err := <-sent; err != nil {
		t.Error(err)
	}
	answer := []byte{0x02, 0x30, 2, 0x0f, 1}
	f.send(espiOOBOut, espiOOBSend, 0x21, 0, uint32(len(answer)), answer)
	if got := <-given; !bytes.Equal(got, answer) {
		t.Errorf("the program is given % x, want % x", got, answer)
	}
}
