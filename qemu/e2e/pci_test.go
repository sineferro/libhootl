// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"sync"
	"testing"

	"github.com/sineferro/libhootl/pcie/configspace"
	"github.com/sineferro/libhootl/pcie/vfiouser"
	"github.com/sineferro/libhootl/qemu/qmp"
)

// Where a q35 machine has its PCI Express configuration space, and where a test puts what a firmware would place.
const (
	ecam      = 0xb0000000
	window    = 0xe0000000 // the root port's
	registers = window     // of the function, its BAR 0
	table     = window + 0x10000
	mailbox   = 0x100000 // in the machine's memory

	portNumber = 4
	function   = ecam + 1<<20          // 01:00.0
	port       = ecam + portNumber<<15 // 00:04.0
)

// card is a function whose BAR 0 has it work: a write there is stored in the machine's memory at mailbox and raises vector 1.
type card struct {
	vfiouser.Nothing
	*vfiouser.Function
	vector uint32

	mu        sync.Mutex
	host      *vfiouser.Host
	failed    error
	resets    int // of the bus
	ownResets int
	detached  chan struct{} // closed as the machine has gone
}

func newCard() *card {
	c := &card{vector: 1, detached: make(chan struct{})}
	c.Function = vfiouser.NewFunction(configspace.Description{
		Vendor: 0x1af4, Device: 0x10f0, SubsystemVendor: 0x1af4, Subsystem: 7, Revision: 3, Class: 0x120000,
		BARs:    []configspace.BAR{{Size: 1 << 16, Wide: true, Prefetchable: true}, {}, {Size: 1 << 13}},
		Vectors: 2, Table: configspace.Place{BAR: 2}, Pending: configspace.Place{BAR: 2, Offset: 1 << 12},
		Speed: 5, Width: 16, Serial: 0x0123456789abcdef,
	}, c)
	return c
}

func (c *card) OnAttach(h *vfiouser.Host) { c.set(func() { c.host = h }) }
func (c *card) OnDetach()                 { close(c.detached) }

func (c *card) set(f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f()
}

func (c *card) OnReset(bus bool) {
	c.set(func() {
		if bus {
			c.resets++
		} else {
			c.ownResets++
		}
	})
}

func (c *card) WriteBAR(bar int, _ uint64, p []byte) {
	if bar != 0 {
		return
	}
	c.set(func() {
		if c.failed = c.host.WriteMemory(mailbox, p); c.failed == nil {
			c.failed = c.host.ReadMemory(mailbox, make([]byte, len(p)))
		}
		c.host.Interrupt(c.vector)
	})
}

// serve serves a function at a socket until the function given ends that, which returns once it has.
func serve(t *testing.T, f *vfiouser.Function) (path string, end func()) {
	t.Helper()
	path = socket(t)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- vfiouser.Serve(ctx, l, f, nil) }()
	end = sync.OnceFunc(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("Serve ends with %v", err)
		}
	})
	t.Cleanup(end)
	return path, end
}

// q35 is an x86 machine with a root port, set up as a firmware does.
func q35(t *testing.T, o qmp.Options) *machine {
	t.Helper()
	m := start(t, x86, o, "-machine", "q35,memory-backend=ram", "-m", "256M",
		"-object", "memory-backend-memfd,id=ram,size=256M,share=on",
		"-device", "pcie-root-port,id=slot1,addr=04.0,chassis=1,slot=1")
	m.setUpPort()
	return m
}

func (m *machine) setUpPort() {
	m.qtest("outl 0xcf8 0x80000060")
	m.qtest("outl 0xcfc %#x", ecam|1)
	m.write32(port+0x18, 1<<8|1<<16)        // the buses behind it
	m.write32(port+0x20, window>>16|window) // its window, of 1 MiB
	m.write32(port+0x04, 6)                 // memory, and a master of the bus
}

// attach puts a function that is served at a path into the root port's slot.
func (m *machine) attach(path string) {
	m.t.Helper()
	m.must("device_add", map[string]any{"driver": "vfio-user-pci", "id": "card", "bus": "slot1",
		"socket": map[string]string{"type": "unix", "path": path}})
}

// setUpCard places the function's BARs, and has its vector v write value to the machine's memory at address.
func (m *machine) setUpCard(v, address, value uint32) {
	m.write32(function+0x10, registers)
	m.write32(function+0x14, 0)
	m.write32(function+0x18, table)
	m.write32(function+0x04, 6)
	entry := uint64(table + 16*v)
	m.write32(entry, address)
	m.write32(entry+4, 0)
	m.write32(entry+8, value)
	m.write32(entry+12, 0)
	at := m.capability(0x11)
	m.write32(at, m.read32(at)|1<<31)
}

// capability is where the function has a capability.
func (m *machine) capability(id uint32) uint64 {
	m.t.Helper()
	for at := m.read32(function+0x34) & 0xff; at != 0; at = m.read32(function+uint64(at)) >> 8 & 0xff {
		if m.read32(function+uint64(at))&0xff == id {
			return function + uint64(at)
		}
	}
	m.t.Fatalf("the function has no capability %#x", id)
	return 0
}

// pciDevices is what the monitor says of the devices behind the root port.
func (m *machine) pciDevices() (behind []pciDevice) {
	m.t.Helper()
	raw, err := m.Query(m.t.Context(), "query-pci", nil)
	var buses []struct {
		Devices []struct {
			Bridge struct{ Devices []pciDevice } `json:"pci_bridge"`
		}
	}
	if err != nil || json.Unmarshal(raw, &buses) != nil {
		m.t.Fatalf("query-pci gives %s, %v", raw, err)
	}
	for _, d := range buses[0].Devices {
		behind = append(behind, d.Bridge.Devices...)
	}
	return behind
}

type pciDevice struct {
	ID struct {
		Vendor, Device, Subsystem uint32
		SubsystemVendor           uint32 `json:"subsystem-vendor"`
	}
	Regions []struct {
		BAR      int
		Address  int64
		Size     uint64
		Prefetch bool
		Wide     bool `json:"mem_type_64"`
	}
}

func TestFunctionOnItsBus(t *testing.T) {
	c := newCard()
	path, _ := serve(t, c.Function)
	m := q35(t, qmp.Options{})
	m.attach(path)
	m.setUpCard(1, mailbox+0x100, 0xcafe)

	found := m.pciDevices()
	if len(found) != 1 || len(found[0].Regions) != 2 {
		t.Fatalf("behind the port is %+v", found)
	}
	d := found[0]
	if d.ID.Vendor != 0x1af4 || d.ID.Device != 0x10f0 || d.ID.SubsystemVendor != 0x1af4 || d.ID.Subsystem != 7 {
		t.Errorf("it is known as %+v", d.ID)
	}
	if r := d.Regions[0]; r.BAR != 0 || r.Size != 1<<16 || r.Address != registers || !r.Prefetch || !r.Wide {
		t.Errorf("its first BAR is %+v", r)
	}
	if r := d.Regions[1]; r.BAR != 2 || r.Size != 1<<13 || r.Address != table || r.Prefetch || r.Wide {
		t.Errorf("its second BAR is %+v", r)
	}
	if got := m.read32(function + 8); got != 0x12000003 {
		t.Errorf("its class and revision are %#x", got)
	}
	link := m.read32(m.capability(0x10) + 0xc)
	if link&0xf != 5 || link>>4&0x3f != 16 {
		t.Errorf("its link is %#x", link)
	}
	serial := uint64(0)
	for at := uint64(0x100); at != 0; at = uint64(m.read32(function+at) >> 20) {
		if m.read32(function+at)&0xffff == 3 {
			serial = uint64(m.read32(function+at+4)) | uint64(m.read32(function+at+8))<<32
		}
	}
	if serial != 0x0123456789abcdef {
		t.Errorf("its serial number is %#x", serial)
	}

	// It is written, writes the machine's memory, and interrupts by a write that the machine told it.
	m.write32(registers+8, 0x600dbeef)
	if got := m.read32(registers + 8); got != 0 {
		t.Errorf("a register that keeps nothing reads as %#x", got)
	}
	c.set(func() {
		if c.failed != nil {
			t.Errorf("the machine's memory: %v", c.failed)
		}
	})
	if got := binary.LittleEndian.Uint32(m.readMemory(mailbox, 4)); got != 0x600dbeef {
		t.Errorf("the function wrote %#x", got)
	}
	m.awaitMemory(mailbox+0x100, 0xcafe)
}

// awaitMemory reads the machine's memory until it holds a value. Of an interrupt that is a write QEMU tells nothing.
func (m *machine) awaitMemory(at uint64, want uint32) {
	m.t.Helper()
	ctx := within(m.t)
	for m.read32(at) != want {
		if ctx.Err() != nil || m.t.Failed() {
			m.t.Fatalf("memory at %#x never held %#x", at, want)
		}
	}
}

func TestFunctionIsReset(t *testing.T) {
	c := newCard()
	path, _ := serve(t, c.Function)
	m := q35(t, qmp.Options{})
	m.attach(path)
	command := func() uint32 { return m.read32(function+4) & 0xffff }
	setUp := func() {
		t.Helper()
		m.setUpCard(1, mailbox, 0)
		if m.read32(function+0x10) != registers|0xc || command() != 6 {
			t.Fatalf("its BAR is %#x and its command register %#x", m.read32(function+0x10), command())
		}
	}

	setUp()
	var before, after int
	c.set(func() { before = c.resets })
	m.must("system_reset", nil)
	m.must("query-status", nil) // which is answered once the reset is over
	c.set(func() { after = c.resets })
	m.setUpPort()
	if after == before {
		t.Error("the function was not told of the machine's reset")
	}
	if bar := m.read32(function + 0x10); bar != 0xc || command() != 0 {
		t.Errorf("after the machine's reset its BAR is %#x and its command register %#x", bar, command())
	}

	// One that the system asks the function itself for. QEMU has the BARs of its own, and keeps them.
	setUp()
	at := m.capability(0x10) + 8
	m.write32(at, m.read32(at)&0xffff|1<<15)
	if command() != 0 {
		t.Errorf("after a reset of its own its command register is %#x", command())
	}
	c.set(func() {
		if c.resets != after || c.ownResets != 1 {
			t.Errorf("the function was told of %d resets of its own and %d more of the bus", c.ownResets, c.resets-after)
		}
	})
}

func TestFunctionIsUnplugged(t *testing.T) {
	c := newCard()
	path, end := serve(t, c.Function)
	deleted := make(chan string, 8)
	m := q35(t, qmp.Options{Handler: func(e qmp.Event) {
		var d struct{ Device string }
		if e.Name == "DEVICE_DELETED" && json.Unmarshal(e.Data, &d) == nil && d.Device != "" {
			deleted <- d.Device
		}
	}})
	m.attach(path)
	m.must("device_del", map[string]any{"id": "card"})
	m.must("system_reset", nil) // no system runs that lets go of it, and a reset does
	select {
	case got := <-deleted:
		if got != "card" {
			t.Errorf("%q was unplugged", got)
		}
	case <-m.proc.Done():
		t.Fatal("the machine ended")
	}
	<-c.detached
	if found := m.pciDevices(); len(found) != 0 {
		t.Errorf("behind the port is still %+v", found)
	}

	// Its slot takes another, by the same socket.
	end()
	next := newCard()
	path, _ = serve(t, next.Function)
	m.attach(path)
	m.setUpPort()
	if got := m.read32(function); got != 0x10f01af4 {
		t.Errorf("the next one is %#x", got)
	}
}

// The machine goes on without a function whose server ended.
func TestServerEndsFirst(t *testing.T) {
	c := newCard()
	path, end := serve(t, c.Function)
	m := q35(t, qmp.Options{})
	m.attach(path)
	m.setUpCard(1, mailbox, 0)
	end()
	<-c.detached
	if got := m.read32(function); got == 0 {
		t.Errorf("a function without a server reads as %#x", got)
	}
	m.must("query-status", nil)
	m.must("quit", nil)
	if how := m.ends(); !how.Success() {
		t.Errorf("the machine ends with %v", how)
	}
}
