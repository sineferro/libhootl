// SPDX-License-Identifier: BSD-3-Clause

package vfiouser

import (
	"sync"
	"sync/atomic"

	"github.com/sineferro/libhootl/pcie/configspace"
)

// Device is the part of an emulated PCI device that differs from device to device: the memory of its BARs, and what it does. A
// Function calls these methods. A device that embeds Nothing has to write only the methods that it needs.
//
// All methods but OnMaster are called from one goroutine, in the order of the machine's messages.
type Device interface {
	// ReadBAR and WriteBAR are accesses by the machine. They stay inside the BAR and have at most MaxTransfer bytes. ReadBAR gets
	// p filled with zeros.
	ReadBAR(bar int, offset uint64, p []byte)
	WriteBAR(bar int, offset uint64, p []byte)

	// OnAttach is called when a machine connects, right after the Function was powered on. The device may use the Host until
	// OnDetach returns. OnReset(true) follows, so that the machine finds nothing of the one before it. It does not follow if
	// OnAttach calls Function.FallOff, as a device does that has its power from elsewhere and is off. If a Migrator is stopped
	// when the machine leaves, it gets OnDetach first and Resume after it. So it does not start work again for a machine that is
	// about to leave, and whose memory another host may already use.
	OnAttach(*Host)
	OnDetach()

	// OnReset is called after OnAttach, and when the machine resets the device. If bus is true, the machine reset the whole bus,
	// as it does when it restarts. If bus is false, it reset only this function. The Function resets the configuration space
	// after OnReset returns. If OnReset calls Function.Describe, that reset already uses the new description.
	//
	// A Migrator is always stopped during OnReset: Quiesce comes before it, unless the device is stopped already, and Resume
	// after it. Only if the machine had stopped the device and resets only this function, the device stays stopped.
	OnReset(bus bool)

	// OnMaster tells the device whether it may now access the machine's memory and interrupt the machine. It is called before
	// OnAttach, and then after everything that can change the answer, so the same answer may come twice. It can be called from
	// any goroutine that calls a method of the Function, with the locks which that goroutine holds. So it must not wait for a
	// lock that is held during such a call, and must not call the Function.
	OnMaster(may bool)
}

// Nothing is a Device that does nothing. Its BARs read as zero and ignore writes.
type Nothing struct{}

var _ Device = Nothing{}

// ReadBAR implements [Device].
func (Nothing) ReadBAR(int, uint64, []byte) {}

// WriteBAR implements [Device].
func (Nothing) WriteBAR(int, uint64, []byte) {}

// OnAttach implements [Device].
func (Nothing) OnAttach(*Host) {}

// OnDetach implements [Device].
func (Nothing) OnDetach() {}

// OnReset implements [Device].
func (Nothing) OnReset(bool) {}

// OnMaster implements [Device].
func (Nothing) OnMaster(bool) {}

// Migrator is a Device that can be saved in a snapshot of the machine, or move to another host with it. For a Device that is not
// a Migrator, the client is told that neither is possible. A device that lacks one of the methods is simply no Migrator, so
// have the compiler check yours: var _ vfiouser.Migrator = (*Card)(nil).
//
// The Function saves and loads its own state itself: the configuration space, the link, the recorded errors, and whether it fell
// off the bus. The device saves and loads only what it has beyond that.
type Migrator interface {
	Device

	// Quiesce finishes the work that the device has started. The device starts no more until Resume.
	//
	// The Function calls the two strictly in turn, first Quiesce and then Resume. A device never gets Quiesce twice without a
	// Resume in between. A device that was stopped always gets its Resume: when the machine goes on, after a reset, and when the
	// machine has left. So a device never meets a new machine while it is stopped.
	Quiesce()
	Resume()

	// Save returns the state of the device. Load replaces the state with a saved one, and gets exactly the bytes that Save
	// returned, of the same StateVersion. The Function calls both only between Quiesce and Resume. If Load needs another
	// description, it calls Function.Describe. After an error of Load the client can only reset the device or leave.
	Save() ([]byte, error)
	Load([]byte) error

	// The Function holds this lock while it saves or loads both the device and itself, so Save and Load must not take it. A
	// program that changes both from another goroutine, as by a power cycle, holds the lock for the whole change. Then no saved
	// state has one half from before the change and the other from after it.
	sync.Locker

	// StateVersion returns the version of what Save returns. Change it whenever a state that was saved before could not be loaded
	// anymore, or would mean something else. The Function refuses a state of another version.
	StateVersion() uint32

	// StateSize returns how many bytes Save returns at most, as an estimate.
	StateSize() uint64
}

// Function is a PCI function as a machine sees it. It owns the configuration space, and handles resets, the link, recorded errors
// and a function that fell off the bus. It passes the rest on to its Device. A device usually embeds its Function.
//
// Serve calls Attach, Detach, Read, Write, Reset, Stop, Continue, Snapshot and Restore on behalf of the machine. A test of a
// device can call them without a socket, from one goroutine. All other methods may be called from any goroutine. See
// Device.OnMaster for the locks that a caller may hold.
type Function struct {
	device   Device
	migrator Migrator // the device, or nil if it is no Migrator
	space    *configspace.Space
	fixed    fixed
	stopped  bool // The migrator had Quiesce, and no Resume since. Only the machine's goroutine uses it.
	off      atomic.Bool
	telling  sync.Mutex // Without it, OnMaster could be called with an old answer last.
}

// fixed is what no new description may change. The client asks only once for the sizes and the vectors, and Restore compares the
// link before the device can describe the function anew.
type fixed struct {
	regions      [RegionCount]uint64
	vectors      uint32
	speed, width int
}

func fixedOf(is configspace.Description) fixed {
	f := fixed{vectors: uint32(is.Vectors), speed: is.Speed, width: is.Width}
	for i, b := range is.BARs {
		f.regions[i] = b.Size
	}
	f.regions[RegionConfig] = configspace.Size
	return f
}

// NewFunction returns the function that a machine uses to reach the device d. It panics if configspace.New refuses the
// description.
func NewFunction(is configspace.Description, d Device) *Function {
	f := &Function{device: d, space: configspace.New(is), fixed: fixedOf(is)}
	f.migrator, _ = d.(Migrator)
	return f
}

// Plain returns a function without a device behind it. A machine finds it and can set it up. Its BARs read as zero.
func Plain(is configspace.Description) *Function { return NewFunction(is, Nothing{}) }

// Regions returns the size of each region by its index. A region that does not exist has the size 0.
func (f *Function) Regions() [RegionCount]uint64 { return f.fixed.regions }

// Vectors returns the number of MSI-X vectors.
func (f *Function) Vectors() uint32 { return f.fixed.vectors }

// Read answers a read by the machine. The caller makes sure that it stays inside the region.
func (f *Function) Read(region uint32, offset uint64, p []byte) {
	clear(p)
	switch {
	case f.off.Load():
		for i := range p {
			p[i] = 0xff
		}
	case region == RegionConfig:
		f.space.Read(offset, p)
	default:
		f.device.ReadBAR(int(region), offset, p)
	}
}

// Write carries out a write by the machine. The caller makes sure that it stays inside the region.
func (f *Function) Write(region uint32, offset uint64, p []byte) {
	switch {
	case f.off.Load():
	case region != RegionConfig:
		f.device.WriteBAR(int(region), offset, p)
	case f.space.Write(offset, p):
		f.reset(false)
	default:
		f.tell()
	}
}

// Reset carries out a reset of the bus. A function that fell off the bus is not reset. In both cases a stopped device goes on.
func (f *Function) Reset() {
	if !f.off.Load() {
		f.reset(true)
	}
	f.Continue()
}

func (f *Function) reset(bus bool) {
	stopped := f.stopped
	f.Stop()
	f.device.OnReset(bus)
	f.space.Reset()
	f.tell()
	if !stopped {
		f.Continue()
	}
}

// Stop has the device finish its work and stand still until Continue. It does nothing if the device is stopped already, or if it
// is no Migrator.
func (f *Function) Stop() {
	if f.migrator != nil && !f.stopped {
		f.stopped = true
		f.migrator.Quiesce()
	}
}

// Continue has a stopped device go on.
func (f *Function) Continue() {
	if f.stopped {
		f.stopped = false
		f.migrator.Resume()
	}
}

// Attach powers the function on, connects a machine, and resets the device unless that has left the bus.
func (f *Function) Attach(h *Host) {
	f.PowerCycle()
	f.device.OnAttach(h)
	if !f.Off() {
		f.reset(true)
	}
}

// Detach disconnects the machine. A stopped device goes on after that.
func (f *Function) Detach() {
	f.device.OnDetach()
	f.Continue()
}

func (f *Function) tell() {
	f.telling.Lock()
	defer f.telling.Unlock()
	f.device.OnMaster(!f.off.Load() && f.space.Master())
}

// Describe changes the description of the function. The machine sees the change after the next reset, power cycle or Restore. The
// sizes of the BARs, the number of vectors and the best link must stay the same. Describe panics if one of them differs, or if
// configspace.New refuses the description.
func (f *Function) Describe(is configspace.Description) {
	f.space.Describe(is)
	if fixedOf(is) != f.fixed {
		panic("vfiouser: a new description must keep the sizes of the BARs, the number of vectors and the best link")
	}
}

// PowerCycle turns the function off and on. That resets the configuration space, clears the recorded errors, and brings back a
// function that fell off the bus. The link stays as SetLink set it. PowerCycle does not call OnReset: the caller resets the
// device.
func (f *Function) PowerCycle() {
	f.space.PowerCycle()
	f.off.Store(false)
	f.tell()
}

// FallOff takes the function off the bus until the next power cycle. Until then, every read by the machine returns ones, and its
// writes and resets are ignored.
func (f *Function) FallOff() {
	f.off.Store(true)
	f.tell()
}

// Off returns whether the function fell off the bus.
func (f *Function) Off() bool { return f.off.Load() }

// SetLink sets the speed and the width at which the link runs. 0 means the best that the function can do. SetLink panics if one
// is above the best link of the description, or if no link has the width.
func (f *Function) SetLink(speed, width int) { f.space.SetLink(speed, width) }

// Link returns what SetLink was last given.
func (f *Function) Link() (speed, width int) { return f.space.Link() }

// RaiseError records a PCI Express error in the function's registers. configspace.Errors returns the possible names.
func (f *Function) RaiseError(name string) error { return f.space.Raise(name) }
