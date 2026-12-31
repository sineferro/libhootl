// SPDX-License-Identifier: BSD-3-Clause

// Package configspace emulates the configuration space of a PCI Express function. A machine finds a function by this space, and
// sets the function up through it.
//
// Description describes the function. Space is made from the description, and answers the machine's reads and writes. It knows
// which bits of each register can be written, and holds the capabilities, the vital product data (VPD) and the recorded errors.
// Package vfiouser puts a Space in front of an emulated device.
package configspace

import (
	"cmp"
	"encoding/binary"
	"errors"
	"maps"
	"slices"
	"sync"
)

// Size is the size of a PCI Express configuration space in bytes.
const Size = 4096

const maxVectors = 2048

// Offsets of the capabilities.
const (
	power   = 0x40
	vpd     = 0x48
	express = 0x60
	msix    = 0x9c
	vendor  = 0xc0
	aer     = 0x100
	serial  = 0x150
	sriov   = 0x180 // This has to be the last one, because a machine emulator adds capabilities of its own after it.
)

var le = binary.LittleEndian

// Description describes a PCI function: what a machine can read in its configuration space.
type Description struct {
	Vendor, Device, SubsystemVendor, Subsystem uint16
	Revision                                   uint8
	Class                                      uint32 // 24 bits

	// BARs has at most 6 entries, one for each register. A Wide BAR cannot be the sixth, and an entry after it must be empty.
	BARs []BAR
	// Vectors is the number of MSI-X vectors, at most 2048. 0 is a function without interrupts.
	Vectors int
	// Table and Pending are where the two MSI-X tables are. The first takes 16 bytes for each vector, and the second takes 8
	// bytes for every 64 vectors or part of them. Both must fit into their BARs and must not overlap. Without Vectors, both
	// are ignored.
	Table, Pending Place
	// Speed and Width are the best that the link can do: the PCI Express generation, up to 7, and the number of lanes, which is
	// 1, 2, 4, 8, 12, 16 or 32. 0 stands for a speed or a width that the machine is not told.
	Speed, Width int

	// Each of these has a capability of its own, which is left out if the field is 0 or nil.
	Serial         uint64
	VPD            []byte // as the function VPD returns it
	VendorSpecific *VendorSpecific
	VFs            *VFs
}

// BAR is a range of memory addresses that a function asks the machine for. A BAR whose Size is 0 does not exist.
type BAR struct {
	Size         uint64 // in bytes: a power of 2, at least 16, and at most 2 GiB unless the BAR is Wide
	Wide         bool   // It takes 64-bit addresses, and so two registers.
	Prefetchable bool
}

// Place is a position in the memory of a BAR.
type Place struct {
	BAR    int    // the index in Description.BARs
	Offset uint32 // a multiple of 8
}

// VFs describes the virtual functions of a physical function.
type VFs struct {
	Count  int    // from 1 to 65535
	Device uint16 // the device ID of each
	BAR    uint64 // the size of BAR 0 of each: a power of 2, at least 4096
}

// VendorSpecific is a capability with registers that the vendor defines.
type VendorSpecific struct {
	// Size is the size of the whole capability, from 4 to 64 bytes. Its first 4 bytes are the head, which Space answers for.
	Size      int
	Registers Registers
}

// Registers reads and writes the registers of a vendor-specific capability. The offset counts from the start of the capability,
// so the first register is at 4. An access may have any size and alignment, but it stays inside the capability.
type Registers interface {
	Read(offset int, p []byte)
	Write(offset int, p []byte)
}

const vendorHead = 4

// Space is the configuration space of one function. All methods may be called from any goroutine. Space holds no lock while it
// calls the vendor's Registers, so these may lock what they need.
type Space struct {
	mu           sync.Mutex
	next         Description // the description that the next reset uses
	speed, width int         // what SetLink was last given
	registers
}

type registers struct {
	is    Description // the description that they were made from
	bytes [Size]byte
	write [Size]byte // which bits a write changes
	clear [Size]byte // which bits are cleared by writing a 1
}

// State is a saved Space, for a snapshot of the machine.
type State struct {
	Bytes        [Size]byte
	Speed, Width int // what SetLink was last given
}

var errState = errors.New("configspace: a saved configuration space that does not fit")

func (s *registers) set16(at int, v, write uint16) {
	le.PutUint16(s.bytes[at:], v)
	le.PutUint16(s.write[at:], write)
}

func (s *registers) set32(at int, v, write uint32) {
	le.PutUint32(s.bytes[at:], v)
	le.PutUint32(s.write[at:], write)
}

// New returns the space of a function that was just powered on. It panics if d breaks a rule that the comments of Description and
// its fields state, because the registers could not show such a function.
func New(d Description) *Space {
	d.mustFit()
	s := &Space{next: d}
	s.renew()
	return s
}

// Describe changes the description of the function. The machine sees the change after the next Reset, PowerCycle or Load.
// Describe panics for the same descriptions as New, and if the link that SetLink set is above the best of d.
func (s *Space) Describe(d Description) {
	d.mustFit()
	s.mu.Lock()
	defer s.mu.Unlock()
	d.mustAllow(s.speed, s.width)
	s.next = d
}

// Reset sets all registers to their initial values, except for the recorded errors and their masks. The PCI Express specification
// has these survive a reset. The link stays as SetLink set it.
func (s *Space) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	const from, to = aer + 4, serial
	errs := s.bytes
	s.renew()
	copy(s.bytes[from:to], errs[from:to])
}

// PowerCycle sets all registers to their initial values, the recorded errors too. The link stays as SetLink set it.
func (s *Space) PowerCycle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.renew()
}

// Save returns the current state. It does not contain the registers of a vendor-specific capability.
func (s *Space) Save() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return State{s.bytes, s.speed, s.width}
}

// Load replaces the current state with a saved one. The function must have the same description as when the state was saved: call
// Describe first if it changed. If Load returns an error, nothing has changed.
func (s *Space) Load(from State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(from); err != nil {
		return err
	}
	s.speed, s.width = from.Speed, from.Width
	s.renew()
	s.bytes = from.Bytes
	return nil
}

// Check returns the error that Load would return for a saved state. It changes nothing.
func (s *Space) Check(from State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.check(from)
}

func (s *Space) check(from State) error {
	if !s.next.allows(from.Speed, from.Width) {
		return errState
	}
	return nil
}

func (s *Space) renew() {
	s.registers = registersOf(s.next)
	s.showLink()
}

func registersOf(f Description) registers {
	s := registers{is: f}
	s.set16(0, f.Vendor, 0)
	s.set16(2, f.Device, 0)
	s.set16(4, 0, 0x0546) // memory, bus mastering, parity and SERR, but no INTx
	const hasCapabilities = 0x10
	s.set16(6, hasCapabilities, 0)
	le.PutUint16(s.clear[6:], 0xf900)
	s.set32(8, f.Class<<8|uint32(f.Revision), 0)
	s.set32(0xc, 0, 0xff)
	for i, b := range f.BARs {
		if b.Size > 0 {
			s.bar(0x10+4*i, b)
		}
	}
	s.set16(0x2c, f.SubsystemVendor, 0)
	s.set16(0x2e, f.Subsystem, 0)
	s.set32(0x3c, 0, 0xff)

	next := 0x34
	capability := func(at int, id byte) {
		s.bytes[next] = byte(at)
		s.bytes[at] = id
		next = at + 1
	}
	capability(express, 0x10)
	s.express()
	if f.VPD != nil {
		capability(vpd, 0x03)
		s.set16(vpd+2, 0, 0xffff)
	}
	if f.Vectors > 0 {
		capability(msix, 0x11)
		s.set16(msix+2, uint16(f.Vectors-1), 0xc000)
		s.set32(msix+4, f.Table.Offset|uint32(f.Table.BAR), 0)
		s.set32(msix+8, f.Pending.Offset|uint32(f.Pending.BAR), 0)
	}
	if f.VendorSpecific != nil {
		capability(vendor, 0x09)
		s.bytes[vendor+2] = byte(f.VendorSpecific.Size)
	}
	capability(power, 0x01)
	const keepsStateInD3 = 1 << 3
	s.set16(power+2, 3, 0)
	s.set16(power+4, keepsStateInD3, 3)

	s.extended(f)
	return s
}

func (s *registers) bar(at int, b BAR) {
	const wide, prefetchable = 1 << 2, 1 << 3
	kind := uint32(0)
	if b.Prefetchable {
		kind |= prefetchable
	}
	if b.Wide {
		kind |= wide
		s.set32(at+4, 0, uint32(-b.Size>>32))
	}
	s.set32(at, kind, uint32(-b.Size))
}

func (s *registers) express() {
	const version, functionReset, roleBased = 2, 1 << 28, 1 << 15
	s.set16(express+2, version, 0)
	s.set32(express+4, functionReset|roleBased|0xfe2, 0) // payloads of up to 512 bytes, any latency
	s.set16(express+8, 0x2810, 0x7fff)
	le.PutUint16(s.clear[express+0xa:], 0xf)
	s.set32(express+0xc, uint32(s.is.Speed|s.is.Width<<4), 0)
	s.set16(express+0x10, 0, 0x0fcb)
	s.set32(express+0x24, 0x1f, 0) // completion timeouts of every range
	s.set16(express+0x28, 0, 0x7fff)
	s.set32(express+0x2c, 1<<(s.is.Speed+1)-2, 0)
	s.set16(express+0x30, uint16(s.is.Speed), 0xffff)
}

func (s *registers) extended(f Description) {
	last := 0
	capability := func(at, id, version int) {
		if last != 0 {
			s.set32(last, le.Uint32(s.bytes[last:])|uint32(at)<<20, 0)
		}
		s.set32(at, uint32(id|version<<16), 0)
		last = at
	}
	capability(aer, 0x01, 2)
	le.PutUint32(s.clear[aer+uncorrectableStatus:], 0xffffffff)
	s.set32(aer+8, 0, 0x07fff030)
	s.set32(aer+0xc, 0x00462030, 0x07fff030) // the default of the specification for which errors are fatal
	le.PutUint32(s.clear[aer+correctableStatus:], 0xffffffff)
	s.set32(aer+0x14, 0x2000, 0xf1c1)
	s.set32(aer+0x18, 0, 0x140)
	if f.Serial != 0 {
		capability(serial, 0x03, 1)
		s.set32(serial+4, uint32(f.Serial), 0)
		s.set32(serial+8, uint32(f.Serial>>32), 0)
	}
	if f.VFs == nil {
		return
	}
	capability(sriov, 0x10, 1)
	s.set16(sriov+8, 0, 0x19)
	s.set16(sriov+0xc, uint16(f.VFs.Count), 0)
	s.set16(sriov+0xe, uint16(f.VFs.Count), 0)
	s.set16(sriov+0x10, 0, 0xffff)
	s.set16(sriov+0x14, 1, 0) // The first one has the number after the physical function, and so on.
	s.set16(sriov+0x16, 1, 0)
	s.set16(sriov+0x1a, f.VFs.Device, 0)
	s.set32(sriov+0x1c, 0x7ff, 0)
	s.set32(sriov+0x20, 1, 0x7ff)
	s.bar(sriov+0x24, BAR{f.VFs.BAR, true, true})
}

// Master returns whether the function may access the machine's memory and interrupt the machine. It may if the machine has
// enabled bus mastering, and has not put the function into a low-power state.
func (s *Space) Master() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	const master, off = 1 << 2, 3
	return s.bytes[4]&master != 0 && s.bytes[power+4]&off == 0
}

// Read answers a read by the machine. The caller makes sure that offset and length stay inside the space.
func (s *Space) Read(offset uint64, p []byte) {
	s.mu.Lock()
	copy(p, s.bytes[offset:])
	own := s.is.VendorSpecific
	s.mu.Unlock()
	if at, part := own.part(offset, p); len(part) > 0 {
		own.Registers.Read(at, part)
	}
}

// Write carries out a write by the machine. The caller makes sure that offset and length stay inside the space. Write returns
// true if the machine asked for a reset of this function. The caller then resets the device and calls Reset.
func (s *Space) Write(offset uint64, p []byte) (reset bool) {
	s.mu.Lock()
	reset = s.change(offset, p)
	own := s.is.VendorSpecific
	s.mu.Unlock()
	if at, part := own.part(offset, p); len(part) > 0 {
		own.Registers.Write(at, part)
	}
	return reset
}

// part returns the part of an access that falls on the vendor's registers, and its offset in the capability.
func (v *VendorSpecific) part(offset uint64, p []byte) (at int, _ []byte) {
	if v == nil {
		return 0, nil
	}
	start := int(offset)
	from, to := max(start, vendor+vendorHead), min(start+len(p), vendor+v.Size)
	if from >= to {
		return 0, nil
	}
	return from - vendor, p[from-start : to-start]
}

func (s *registers) change(offset uint64, p []byte) (reset bool) {
	for i, v := range p {
		at := int(offset) + i
		b := s.bytes[at]
		b = b&^s.write[at] | v&s.write[at]
		s.bytes[at] = b &^ (v & s.clear[at])
		reset = reset || at == express+9 && v&0x80 != 0
		if at == vpd+3 && s.bytes[vpd] == 0x03 {
			s.readVPD(le.Uint16(s.bytes[vpd+2:]))
		}
	}
	return reset
}

func (s *registers) readVPD(address uint16) {
	const done = 0x8000
	if address&done != 0 {
		return // Writes are not supported. The flag stays set, and the tool times out.
	}
	var data [4]byte
	if int(address) < len(s.is.VPD) {
		copy(data[:], s.is.VPD[address:])
	}
	copy(s.bytes[vpd+4:], data[:])
	le.PutUint16(s.bytes[vpd+2:], address|done)
}

// SetLink sets the speed and the width at which the link runs. 0 means the best that the function can do. SetLink panics if one
// is above the best of the last description, or if no link has the width.
func (s *Space) SetLink(speed, width int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next.mustAllow(speed, width)
	s.speed, s.width = speed, width
	s.showLink()
}

// Link returns what SetLink was last given.
func (s *Space) Link() (speed, width int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.speed, s.width
}

func (s *Space) showLink() {
	const commonClock = 1 << 12
	s.set16(express+0x12, uint16(cmp.Or(s.speed, s.is.Speed)|cmp.Or(s.width, s.is.Width)<<4|commonClock), 0)
}

const (
	uncorrectableStatus = 4
	correctableStatus   = 0x10
)

const unsupportedRequest = "unsupported-request"

// errorBits maps the name of an error to its bit in the status register. For uncorrectable errors, which have a register of their
// own, 32 is added.
var errorBits = map[string]int{
	"receiver-error": 0, "bad-tlp": 6, "bad-dllp": 7, "replay-rollover": 8, "replay-timeout": 12,

	"data-link": 32 + 4, "surprise-down": 32 + 5, "poisoned-tlp": 32 + 12, "flow-control": 32 + 13, "completion-timeout": 32 + 14,
	"completer-abort": 32 + 15, "unexpected-completion": 32 + 16, "receiver-overflow": 32 + 17, "malformed-tlp": 32 + 18,
	"ecrc": 32 + 19, unsupportedRequest: 32 + 20,
}

// Errors returns the names that Raise knows, in the order of their bits.
func Errors() (correctable, uncorrectable []string) {
	for _, name := range slices.SortedFunc(maps.Keys(errorBits), func(a, b string) int { return errorBits[a] - errorBits[b] }) {
		if errorBits[name] < 32 {
			correctable = append(correctable, name)
		} else {
			uncorrectable = append(uncorrectable, name)
		}
	}
	return correctable, uncorrectable
}

// ErrUnknown is returned by Raise for a name that is not among Errors.
var ErrUnknown = errors.New("configspace: no such PCI Express error")

// Raise records an error in the function's registers, as if it had happened on the link. Errors returns the possible names.
func (s *Space) Raise(name string) error {
	bit, known := errorBits[name]
	if !known {
		return ErrUnknown
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	const correctable, nonFatal, fatal, unsupported = 1, 2, 4, 8
	status, kind := aer+correctableStatus, byte(correctable)
	if bit >= 32 {
		bit -= 32
		status, kind = aer+uncorrectableStatus, nonFatal
		if le.Uint32(s.bytes[aer+0xc:])>>bit&1 != 0 {
			kind = fatal
		}
		if le.Uint32(s.bytes[status:]) == 0 {
			s.bytes[aer+0x18] = s.bytes[aer+0x18]&^0x1f | byte(bit) // This is the first error since the machine cleared them.
		}
	}
	if name == unsupportedRequest {
		kind |= unsupported
	}
	le.PutUint32(s.bytes[status:], le.Uint32(s.bytes[status:])|1<<bit)
	s.bytes[express+0xa] |= kind
	return nil
}
