// SPDX-License-Identifier: BSD-3-Clause

package pldm

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/mctp"
)

// maxImage is the largest image the device takes.
const maxImage = 64 << 20

// queued is how many frames of the controller's wait for the device.
const queued = 8

var (
	errElsewhere = errors.New("a message for another endpoint ID")
	errType      = errors.New("a message of a type the device has not")
	errUnasked   = errors.New("a response to no request of the device")
	errQueue     = errors.New("a frame while the queue was full")
)

// State is what a Part holds.
type State struct {
	// Active is the version that runs, and Pending one that is written and not yet running, or empty. They are of 1 to 255
	// bytes. While Active is empty or one is longer, the controller is given an error in place of the versions.
	Active, Pending string
	// Applying is true while the Part still writes what Flash gave it.
	Applying bool
	// FellBack is true if the Part refused what it was given and runs what it ran before.
	FellBack bool
	// Gone is true for a part that is absent or has no power. The Device answers nothing then.
	Gone bool
	// Methods are the ways to activate a pending version, as the bits of ComponentActivationMethods.
	Methods uint16
}

// Part is what the Device stands for. Run calls its methods, and Changed calls State.
type Part interface {
	State() State
	// Allowed reports whether the part takes an update to the version.
	Allowed(version string) bool
	// Flash has the part take the version, and reports whether it does. It does not wait until that is done: State says so, and
	// Changed has the Device look. Just before it changes anything, Flash must call wanted, and change nothing if that is false,
	// because the update was given up.
	Flash(version string, wanted func() bool) bool
}

// Config is what the Device is. All of it but Clock and Log is told to the controller or used on the bus.
type Config struct {
	Address    uint8        // of the Device, 7 bits
	Controller uint8        // the address at which the management controller takes messages, 7 bits
	IANA       uint32       // the enterprise number of who made it
	UUID       [16]byte     // of the Device
	Component  uint16       // the identifier of its one component
	Clock      clock.Clock  // measures the timeouts; nil means the real clock
	Log        *slog.Logger // receives warnings, each of them only once; nil drops them
}

// Device is the firmware device. Make it with New. As an i2c.Device it takes what the controller writes. Those methods answer at
// once, and Run does the rest.
type Device struct {
	cfg  Config
	part Part

	queue  chan []byte
	kick   chan struct{}
	silent atomic.Bool // the part was gone at the last Changed, or at the start of Run if that was later
	cut    atomic.Bool // the power has gone, and Run has not begun since

	// The target's, which one connection at a time drives.
	in   []byte
	open bool
	full bool

	dmu      sync.Mutex
	drops    map[error]int
	unlogged []error

	memory // Run's alone
}

// memory is what the device holds only while it has power.
type memory struct {
	re   mctp.Reassembler
	out  [][]byte
	eid  uint8
	tid  uint8
	done []answered

	state, previous uint8
	reason, auxFail uint8
	idleAt          time.Time // FD_T1; zero outside update mode

	agent     uint8 // the agent's EID
	transfer  uint32
	version   string
	applied   bool // the component has been applied in this update
	activated bool
	waiting   bool // for the part's apply

	offset, size uint32
	bad          int
	delayUntil   time.Time

	asked    *asking
	instance uint8
	tag      uint8
}

// New makes a Device that has no endpoint ID yet and is in no update.
func New(cfg Config) *Device {
	cfg.Clock = cmp.Or(cfg.Clock, clock.Real())
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Device{cfg: cfg, queue: make(chan []byte, queued), kick: make(chan struct{}, 1), drops: map[error]int{}}
}

// Bind gives the Device its Part. Call it before Run and Changed.
func (d *Device) Bind(p Part) { d.part = p }

func (d *Device) look() State {
	if d.part == nil {
		return State{}
	}
	return d.part.State()
}

// Changed tells the Device that its Part may hold something new. It never waits.
func (d *Device) Changed() {
	d.silent.Store(d.look().Gone)
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

// PowerLost tells the Device that its power has gone. It forgets the update and its endpoint ID, and takes and sends nothing
// until Run is called again, except for a frame that is on its way. It never waits.
func (d *Device) PowerLost() { d.cut.Store(true) }

// powerUp forgets what the power's loss took. It is called where no other Run and no connection of one is left.
func (d *Device) powerUp() {
	if !d.cut.Load() {
		return
	}
	for len(d.queue) > 0 {
		<-d.queue
	}
	d.memory = memory{}
	d.cut.Store(false)
}

// lookAtStart finds whether the part is gone. If Changed comes meanwhile, what it stored is newer than the first look, and the
// second look agrees with it.
func (d *Device) lookAtStart() {
	for again := true; again; {
		gone := d.look().Gone
		d.silent.Store(gone)
		again = d.look().Gone != gone
	}
}

// Start begins a transfer of the controller's. A read is refused.
func (d *Device) Start(read bool) bool {
	d.in = d.in[:0]
	d.open = !read && !d.silent.Load() && !d.cut.Load()
	d.full = len(d.queue) == cap(d.queue)
	return d.open
}

// Write takes a byte of the frame, up to the longest a frame has.
func (d *Device) Write(b byte) bool {
	switch {
	case !d.open:
		return false
	case d.full:
		d.drop(errQueue)
	case len(d.in) == mctp.MaxFrame:
		d.drop(mctp.ErrFrameSize)
	default:
		d.in = append(d.in, b)
		return true
	}
	d.open = false
	return false
}

// Read gives what an undriven bus does: the device is never read.
func (d *Device) Read() byte { return 0xff }

// Stop hands the frame on.
func (d *Device) Stop() {
	if d.open && len(d.in) > 0 {
		select {
		case d.queue <- bytes.Clone(d.in):
		default:
			d.drop(errQueue)
		}
	}
	d.open = false
}

func (d *Device) drop(class error) {
	d.dmu.Lock()
	defer d.dmu.Unlock()
	if d.drops[class] == 0 {
		d.unlogged = append(d.unlogged, class)
	}
	d.drops[class]++
}

// dropEach counts every error that err joins.
func (d *Device) dropEach(err error) {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		for _, x := range j.Unwrap() {
			d.dropEach(x)
		}
	} else if err != nil {
		d.drop(err)
	}
}

// flush logs each class of drop that has not been logged.
func (d *Device) flush() {
	d.dmu.Lock()
	classes := d.unlogged
	d.unlogged = nil
	d.dmu.Unlock()
	for _, c := range classes {
		d.cfg.Log.Warn("the firmware device on the I2C bus dropped input, said once for each cause: " + c.Error())
	}
}

// Run does the work of the Device until ctx ends. dial connects to the socket of a QEMU device
// i2c-extern-controller on the same bus. Run calls it when there is something to write, and again after a connection is lost.
// What could not be written is dropped, and the protocol asks again.
//
// Only one Run may be under way. Before a Run after PowerLost, also the connection that i2c.Serve had must have ended.
func (d *Device) Run(ctx context.Context, dial func(context.Context) (net.Conn, error)) {
	w := &wire{clock: d.cfg.Clock, dial: dial, to: d.cfg.Controller}
	defer w.close()
	d.run(ctx, w.send)
}

func (d *Device) run(ctx context.Context, send func(context.Context, []byte) error) {
	clk := d.cfg.Clock
	d.powerUp()
	d.lookAtStart()
	for ctx.Err() == nil {
		for _, f := range d.take() {
			if d.silent.Load() || d.cut.Load() {
				break
			}
			if err := send(ctx, f); err != nil && ctx.Err() == nil {
				d.drop(err)
			}
		}
		d.flush()
		var t clock.Timer
		var due <-chan time.Time
		if at := d.next(); !at.IsZero() {
			t = clk.NewTimerAt(at)
			due = t.C()
		}
		select {
		case <-ctx.Done():
		case f := <-d.queue:
			d.receive(f, clk.Now())
		case <-d.kick:
			d.changed(clk.Now())
		case <-due:
			d.expire(clk.Now())
		}
		if t != nil {
			t.Stop()
		}
	}
}

// take gives the frames to be written, each as it follows the destination's address.
func (d *Device) take() [][]byte {
	out := d.out
	d.out = nil
	return out
}

// next is when the device next has something to do of its own; zero for never.
func (d *Device) next() time.Time {
	var at time.Time
	sooner := func(t time.Time) {
		if !t.IsZero() && (at.IsZero() || t.Before(at)) {
			at = t
		}
	}
	sooner(d.idleAt)
	sooner(d.delayUntil)
	if d.asked != nil {
		sooner(d.asked.due)
	}
	return at
}

// receive takes one frame of the controller's.
func (d *Device) receive(b []byte, now time.Time) {
	f, err := mctp.DecodeFrame(d.cfg.Address, b)
	if err != nil {
		d.drop(err)
		return
	}
	m, done, err := d.re.Add(f, now)
	d.dropEach(err)
	if !done {
		return
	}
	switch {
	case m.DestEID != 0 && m.DestEID != d.eid:
		d.drop(errElsewhere)
	case m.Type == mctp.TypeControl:
		d.control(m)
	case m.Type == mctp.TypePLDM:
		d.message(m, now)
	default:
		d.drop(errType)
	}
}

// post writes a message to the controller.
func (d *Device) post(m mctp.Message) {
	m.SrcEID = d.eid
	packets, err := m.Packets()
	if err != nil {
		d.drop(err)
		return
	}
	for _, p := range packets {
		b, err := mctp.Frame{Dest: d.cfg.Controller, Src: d.cfg.Address, Packet: p}.Append(nil)
		if err != nil {
			d.drop(err)
			return
		}
		d.out = append(d.out, slices.Clip(b))
	}
}

func (d *Device) respond(to mctp.Message, body []byte) {
	d.post(mctp.Message{DestEID: to.SrcEID, Tag: to.Tag, Type: to.Type, Body: body})
}
