// SPDX-License-Identifier: BSD-3-Clause

// Package espi plays the chipset of a server for the management controller that a QEMU emulates. On a real board, the two are
// connected by the eSPI bus. Through it, the controller's firmware sees whether the server is on or in reset, asks for the
// chipset's temperature and clock, and reads and writes the chipset's flash. Either end can send the other a message.
//
// Make a Host with New. Connect to the socket of QEMU's device espi-extern, and run Serve with the connection. Call Set each
// time the server's power changes. Set does not wait for the firmware. Call Settle if you need to know that the firmware can see
// the change. Send sends a message to the firmware.
//
// The device works with the eSPI controller of an AST2600. QEMU itself does not have it. It is in the builds of
// github.com/sineferro/qemu-build, from 11.2.0-sineferro-4 on.
package espi

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/sineferro/libhootl/clock"
)

const (
	// stepBound is how long the host waits for the firmware to acknowledge a warning, or for the emulator to report a change.
	// After that it continues without, as a chipset does.
	stepBound = time.Second
	// resetHold is how long a reset lasts at least. For a chipset it is a millisecond or more. An emulated firmware needs longer
	// to see both the start and the end of the reset.
	resetHold = 10 * time.Millisecond
	// settleBound is how long Settle waits.
	settleBound = 2 * time.Second
	// maxAnswers is how many answers may wait for the firmware. Further requests get no answer.
	maxAnswers = 8
)

// The configuration registers of the bus's channels, and their bits.
const (
	regPeripheral uint16 = 0x10
	regWires      uint16 = 0x20
	regOOB        uint16 = 0x30
	regFlash      uint16 = 0x40

	channelEnable uint32 = 1 << 0
	channelReady  uint32 = 1 << 1
	channelUp            = channelEnable | channelReady
	// busMaster is a bit of the peripheral channel. The host sets it when the server leaves its reset, and a reset clears it. The
	// emulator reports the register, so the host can tell whether the emulator has seen the start and the end of a reset.
	busMaster uint32 = 1 << 2
)

// The virtual wires. A message has two bytes for each group of wires: the index of the group, and a byte whose lower half has the
// levels and whose upper half says which of them are valid. All are the host's, except the firmware's resetAcknowledged.
const (
	groupSleep, sleepS3, sleepS4, sleepS5 = 0x02, 1 << 0, 1 << 1, 1 << 2
	groupReset, susStat, platformReset    = 0x03, 1 << 0, 1 << 1
	groupWarn, resetWarning               = 0x07, 1 << 0
	groupSus, susWarn                     = 0x41, 1 << 0
	groupFirmware, resetAcknowledged      = 0x06, 1 << 3
)

// Power is the state of the server's power.
type Power int

const (
	Off      Power = iota // off, but with mains power, so that the chipset still runs
	Starting              // the power is on, and the server is still held in reset
	On                    // the server runs
)

// Computer is the state of the server that the firmware is to see. To show a reset or a power cycle, change the number: the host
// only compares it with the last one.
type Computer struct {
	Power  Power
	Resets uint64 // how often the server was reset
	Cycles uint64 // how often its power was cycled
}

// Config has the settings of a Host. The zero value works. Serve calls the functions and writes to Log, one at a time, and the
// bus stands still until they return. They may call the Host. A call of Settle or Send there waits in vain.
type Config struct {
	Clock       clock.Clock        // measures the timeouts; nil means the real clock
	Temperature func() (int, bool) // the chipset's temperature in degrees Celsius, or false if unknown; nil means unknown
	Now         func() time.Time   // the time that the server's clock shows; nil means the time of Clock
	Log         *slog.Logger       // receives warnings, each of them only once; nil drops them
	Flash       *Flash             // the chipset's flash; nil means that the firmware cannot reach one
	// Answer is given each message of the firmware that asks for neither the temperature nor the clock, in the form that Send
	// takes. It returns the answer, or nil if there is to be none, and false if it does not know the message, which is then
	// logged. Nil knows no message.
	Answer func(message []byte) (answer []byte, known bool)

	identity func() uint64 // for tests; nil means random
}

// phase is what the host waits for before it changes more wires.
type phase int

const (
	still  phase = iota // for nothing
	rising              // for the emulator to report the end of the reset
	warned              // for the firmware to acknowledge the warning of a reset
	down                // for the emulator to report the start of the reset, and for resetHold to pass
)

// Host is the chipset's side of the bus. It keeps its state when the connection to QEMU ends, and continues with the next one.
// All methods are safe for concurrent use, but only one Serve may run at a time.
type Host struct {
	// Only Serve talks to the emulator. Everybody else sets want and waits on changed. mu guards all that they share, and is not
	// held while a function of Config runs.

	cfg   Config
	nudge chan struct{}

	mu      sync.Mutex
	link    link
	answers [][]byte
	sends   []*sending // that wait for their turn
	sending *sending   // the one that waits for the emulator to take its message, or nil
	want    Computer
	logged  map[string]bool
	// changed is closed and replaced when the wires show the computer, and when the connection ends.
	changed chan struct{}
	// moves is a count that goes up with each connection and each change of a wire. spent is its value when a Settle last ran out
	// of time. While the two are equal, nothing has changed since, and another Settle would wait in vain.
	moves, spent uint64
	// readied has the channels that the firmware was ever ready for, in the order of channelNames.
	readied [4]bool

	// question is a packet that is still to be answered, and request a request for the flash that is still to be carried out.
	// Serve does either before it takes the next message. completion is the answer to the last request, still to be sent. One is
	// enough: the emulator sends no request before the last is complete, unless the firmware or its flash channel was reset. Then
	// nobody waits for the last completion any more, and that of the new request may replace it.
	question   []byte
	request    *access
	completion []byte
	// state is what the emulator last reported. It stays when the connection ends: the next report has another count of restarts
	// if the firmware restarted in the meantime. counted is true if state came from this same emulator, whose id is emulator.
	// Only then can the two counts be compared.
	state    state
	counted  bool
	emulator uint64
	refused  bool // the last connection ended between the emulator's hello and its state

	// The rest is for the current connection, and begin sets it anew.
	connected  bool
	met        bool // the emulator said hello
	stated     bool // the emulator sent its state
	configured bool
	shown      Computer // says nothing until configured is true
	phase      phase
	since      time.Time
	acked      bool
	out        []byte
}

// New returns a host. Its computer is off until Set is called.
func New(cfg Config) *Host {
	cfg.Clock = cmp.Or(cfg.Clock, clock.Real())
	if cfg.Temperature == nil {
		cfg.Temperature = func() (int, bool) { return 0, false }
	}
	if cfg.Now == nil {
		cfg.Now = cfg.Clock.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.identity == nil {
		cfg.identity = randomIdentity
	}
	return &Host{cfg: cfg, nudge: make(chan struct{}, 1), link: link{id: cfg.identity()}, logged: map[string]bool{},
		changed: make(chan struct{}), moves: 1}
}

func randomIdentity() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:]) // it never fails
	return max(binary.LittleEndian.Uint64(b[:]), 1)
}

// Set changes the state of the server that the firmware sees. It returns at once.
func (h *Host) Set(c Computer) {
	h.mu.Lock()
	h.want = c
	h.mu.Unlock()
	h.wake()
}

// wake has Serve look at what is wanted.
func (h *Host) wake() {
	select {
	case h.nudge <- struct{}{}:
	default: // the host has not looked since the last time, and will find this too
	}
}

// Settle waits until the wires show the state from the last Set, and returns true. If the server is on, that includes the end of
// its reset. The emulator has then confirmed the last reset. If it does not do so within a second, Settle returns true without
// that, because a server does not wait for its firmware either.
//
// Settle returns false after 2 seconds, or when ctx ends. It returns false at once if no emulator is connected. After it has run
// out of time once, it does not wait again until something changes on the bus. A program can therefore call it before each step
// of the server, and an emulator that hangs delays only the first.
func (h *Host) Settle(ctx context.Context) bool {
	var bound clock.Timer
	var began uint64
	for {
		h.mu.Lock()
		on, changed := h.connected, h.changed
		settled := on && h.configured && h.phase == still && h.shown == h.want
		moves, spent := h.moves, h.spent
		h.mu.Unlock()
		if settled || !on || moves == spent {
			return settled
		}
		if bound == nil {
			bound, began = h.cfg.Clock.NewTimer(settleBound), moves
			defer bound.Stop()
		}
		select {
		case <-changed:
		case <-bound.C():
			h.mu.Lock()
			h.spent = began // has no effect if something moved in the meantime
			h.mu.Unlock()
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// Serve runs the host on conn, a connection to the socket of QEMU's device, and closes conn at the end. It returns when the
// connection ends: nil if it ended between two messages, and an error otherwise. The error wraps ErrFrame or ErrVersion if the
// emulator is to blame. To end Serve, close conn. To continue, connect again and call Serve again.
func (h *Host) Serve(conn net.Conn) error {
	frames, failed := make(chan frame), make(chan error, 1)
	quit := make(chan struct{})
	var reader sync.WaitGroup
	reader.Go(func() {
		for {
			f, err := readFrame(conn)
			if err != nil {
				failed <- err
				return
			}
			select {
			case frames <- f:
			case <-quit:
				return
			}
		}
	})
	defer reader.Wait()
	defer conn.Close()
	defer close(quit)
	h.begin()
	defer h.end()
	var timer clock.Timer
	var fires <-chan time.Time
	var set time.Time // when the timer fires, or zero if there is none
	disarm := func() {
		if timer != nil {
			timer.Stop()
		}
		timer, fires, set = nil, nil, time.Time{}
	}
	defer func() { disarm() }()
	for {
		now := h.cfg.Clock.Now()
		out, due := h.step(now)
		if len(out) > 0 {
			if _, err := conn.Write(out); err != nil {
				return err
			}
		}
		if h.work() {
			continue
		}
		if !due.Equal(set) {
			disarm()
			if !due.IsZero() {
				timer = h.cfg.Clock.NewTimer(due.Sub(now))
				fires, set = timer.C(), due
			}
		}
		var err error
		select {
		case f := <-frames:
			err = h.take(f)
		case err = <-failed:
		case <-h.nudge:
		case <-fires:
			disarm()
		}
		switch {
		case err == io.EOF:
			return nil
		case err != nil:
			return err
		}
	}
}

// begin starts a connection. It sends the hello, and takes the bus out of reset.
func (h *Host) begin() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.connected, h.met, h.stated, h.configured = true, false, false, false
	h.phase, h.acked, h.out = still, false, nil
	h.moves++
	h.say(h.link.hello().frame())
	h.say(frame{typeReset, []byte{1}})
}

func (h *Host) end() {
	h.mu.Lock()
	defer h.mu.Unlock()
	// An emulator that does not accept this end's counts ends the connection there, and would again. Once may be chance.
	if again := h.refused; h.met && !h.stated {
		if h.refused = !again; again {
			h.link.renew(h.cfg.identity())
		}
	}
	h.connected = false
	h.moves++
	h.tell()
}

// tell wakes all calls of Settle.
func (h *Host) tell() {
	close(h.changed)
	h.changed = make(chan struct{})
}

func (h *Host) say(f frame) { h.out = f.append(h.out) }

func (h *Host) wire(groups ...byte) {
	h.moves++
	h.say(frame{typeWires, groups})
}

// log writes a warning, unless it was written before. The caller does not hold the lock.
func (h *Host) log(s string) {
	h.mu.Lock()
	first := !h.logged[s]
	h.logged[s] = true
	h.mu.Unlock()
	if first {
		h.cfg.Log.Warn(s)
	}
}

// work does what the firmware asked for, and returns false if there is nothing to do. It does so without the lock, so that a
// slow Chip or function delays only the bus, and not a caller of Set.
func (h *Host) work() bool {
	h.mu.Lock()
	question, request := h.question, h.request
	h.question, h.request = nil, nil
	h.mu.Unlock()
	if question != nil {
		h.reply(question)
	}
	if request != nil {
		h.access(*request)
	}
	return question != nil || request != nil
}

// take handles a message from the emulator.
func (h *Host) take(f frame) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if (f.kind == typeHello) == h.met {
		return ErrFrame
	}
	switch f.kind {
	case typeHello:
		return h.meet(f.body)
	case typeState:
		h.restate(parseState(f.body))
	case typeWires:
		for i := 0; i < len(f.body); i += 2 {
			if g, d := f.body[i], f.body[i+1]; g == groupFirmware && d>>4&resetAcknowledged != 0 {
				h.acked = d&resetAcknowledged != 0
			}
		}
	case typeOOB:
		return h.asked(f.body)
	case typeFlash:
		return h.requested(f.body)
	case typeTaken:
		if err := h.link.gone(f.body); err != nil {
			return err
		}
		if f.body[0] == oobChannel.code() {
			var lost error
			if f.body[1] != 0 {
				lost = ErrReset // the emulator threw it away
			}
			h.finish(lost)
		}
	default:
		return ErrFrame
	}
	return nil
}

func (h *Host) meet(b []byte) error {
	them, err := parseHello(b)
	if err != nil {
		return err
	}
	fresh, err := h.link.meet(them)
	if err != nil {
		h.link.renew(h.cfg.identity())
		return err
	}
	if fresh {
		if h.counted && them.id == h.emulator { // it goes on, and only the counts of the two ends begin anew
			h.finish(ErrUnsure)
			h.dropAnswers()
		} else { // its firmware did not ask for anything yet
			h.finish(ErrReset)
			h.forget()
			h.counted = false
		}
	}
	h.met, h.emulator = true, them.id
	return nil
}

// restate handles the emulator's report of its state.
//
// The firmware may have restarted, even while nobody was connected. It has then forgotten its requests, so their answers are
// dropped. Otherwise the messages that the last connection left untaken are sent again.
//
// The hello has told whether the message of a Send was taken before the last connection ended. If the firmware restarted, nobody
// knows whether that was before or after. While the connection lasts, the emulator's word on the message is still to come.
//
// If the bus is in reset again, the controller has lost its configuration and the wires. The host ends the reset, and sets
// everything up again after it.
func (h *Host) restate(s state) {
	another := h.counted && s.controllers != h.state.controllers
	if another {
		h.forget()
		h.acked = false
	}
	if !h.stated {
		switch taken := h.link.free(oobChannel); {
		case taken && another:
			h.finish(ErrUnsure)
		case taken:
			h.finish(nil)
		case another:
			h.finish(ErrReset)
		}
		for _, f := range h.link.untaken(another) {
			h.say(f)
		}
	}
	h.state, h.stated, h.counted, h.refused = s, true, true, false
	if h.configured && !s.released {
		h.configured, h.phase, h.acked = false, still, false
		h.say(frame{typeReset, []byte{1}})
	}
	for i, r := range [...]uint32{s.peripheral, s.wires, s.oob, s.flash} {
		h.readied[i] = h.readied[i] || r&channelReady != 0
	}
}

// dropAnswers drops the firmware's requests and the answers that were not sent.
func (h *Host) dropAnswers() { h.answers, h.question, h.request, h.completion = nil, nil, nil, nil }

// forget is dropAnswers for a firmware that is another now. It also ends each Send that began before that and whose message has
// not gone out. One that began before there was any firmware goes on.
func (h *Host) forget() {
	h.dropAnswers()
	if !h.counted {
		return
	}
	for _, s := range h.sends {
		s.done <- ErrReset
	}
	h.sends = nil
}

var channelNames = [...]string{"peripheral", "virtual wires", "OOB messages", "flash access"}

// Readied returns the channels of the bus that the firmware has been ready to use at any time: "peripheral", "virtual wires",
// "OOB messages" and "flash access".
func (h *Host) Readied() (names []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, was := range h.readied {
		if was {
			names = append(names, channelNames[i])
		}
	}
	return names
}

// asked handles an OOB message from the firmware. reply answers it.
func (h *Host) asked(body []byte) error {
	packet := body[oobPrefix:]
	if int(packet[1]&0x0f)<<8|int(packet[2]) != len(packet)-packetHeader {
		return ErrFrame
	}
	k, err := h.link.take(oobChannel, body)
	if err != nil {
		return err
	}
	h.say(k)
	h.question = packet
	return nil
}

// reply queues the answer to a packet from the firmware.
func (h *Host) reply(packet []byte) {
	var a []byte
	known := packet[0] == cycleOOB
	if known {
		a, known = h.cfg.answer(packet[packetHeader:])
	}
	switch {
	case !known:
		h.log("the firmware asked the chipset over eSPI for what it does not know: it gets no answer")
		return
	case a == nil:
		return
	case !sendable(a):
		h.log("an answer to the firmware over eSPI has a length that the bus does not allow: it is not sent")
		return
	}
	h.mu.Lock()
	full := len(h.answers) == maxAnswers
	if !full {
		h.answers = append(h.answers, oobMessage(packet[1]&0xf0, a))
	}
	h.mu.Unlock()
	if full {
		h.log("the firmware does not take the chipset's answers over eSPI: some of its requests get none")
	}
}

// step does everything that can be done at the time now. It returns the bytes to send, and the time at which to call it again if
// nothing arrives before. The zero time means never.
func (h *Host) step(now time.Time) (out []byte, due time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.met && h.stated && h.state.released {
		if !h.configured {
			h.setUp(now)
		}
		for h.move(now) {
		}
		if h.state.oob&channelUp == channelUp && h.link.free(oobChannel) {
			switch {
			case len(h.answers) > 0:
				h.say(h.link.send(oobChannel, h.answers[0]))
				h.answers = h.answers[1:]
			case len(h.sends) > 0:
				h.sending, h.sends = h.sends[0], h.sends[1:]
				h.say(h.link.send(oobChannel, h.sending.body))
			}
		}
		if h.state.flash&channelUp == channelUp && h.link.free(flashChannel) && h.completion != nil {
			h.say(h.link.send(flashChannel, h.completion))
			h.completion = nil
		}
		switch {
		case h.phase == down && now.Sub(h.since) < resetHold:
			due = h.since.Add(resetHold)
		case h.phase != still:
			due = h.since.Add(stepBound)
		}
	}
	out, h.out = h.out, nil
	return out, due
}

// setUp enables the channels with everything that the controller supports, and sends the current level of every wire. Changes
// that happened while nobody was connected are lost, because a wire only has a level.
func (h *Host) setUp(now time.Time) {
	h.configured = true
	h.say(configure(regWires, channelEnable|h.state.wires>>8&0x3f<<16))
	h.say(configure(regOOB, channelEnable|h.state.oob>>4&3<<8))
	if h.cfg.Flash != nil {
		h.say(flashConfig(h.state.flash))
	}
	h.shown = h.want
	switch h.want.Power {
	case Off:
		h.wire(groupReset, told(susStat|platformReset, 0), groupSleep, told(sleepS3|sleepS4|sleepS5, 0))
	case Starting:
		h.wire(groupReset, told(susStat|platformReset, 0), groupSleep, told(sleepS3|sleepS4|sleepS5, sleepS3|sleepS4|sleepS5))
	case On:
		h.wire(raised(Off, On)...)
	}
	h.wire(groupWarn, told(resetWarning, 0), groupSus, told(susWarn, susWarn))
	if h.want.Power == On {
		h.release(now)
	}
	if h.want.Power != On && h.state.peripheral&busMaster != 0 {
		h.phase, h.since = down, now
	}
	h.tell()
}

// told returns the second byte of a group: the wires of mask get these levels.
func told(mask, levels byte) byte { return mask<<4 | levels }

// raised returns the changes of the wires when the power goes up from one state to another, in the order of a chipset.
func raised(from, to Power) (groups []byte) {
	if from == Off && to != Off {
		groups = append(groups, groupSleep, told(sleepS5, sleepS5), groupSleep, told(sleepS4, sleepS4),
			groupSleep, told(sleepS3, sleepS3))
	}
	if to == On {
		groups = append(groups, groupReset, told(susStat, susStat), groupReset, told(platformReset, platformReset))
	}
	return groups
}

// release sets busMaster after the wires have ended the reset. When the emulator reports that bit, it has seen the wires too.
func (h *Host) release(now time.Time) {
	h.say(configure(regPeripheral, h.state.peripheral&^channelReady|channelEnable|busMaster))
	h.state.peripheral &^= busMaster // only a new report counts, not the last one
	h.phase, h.since = rising, now
}

// move changes the wires by one step towards the wanted state. It returns true if another step may follow at once.
func (h *Host) move(now time.Time) bool {
	late := now.Sub(h.since) >= stepBound
	switch h.phase {
	case rising:
		if h.state.peripheral&busMaster == 0 && !late {
			return false
		}
		h.phase = still
	case warned:
		if !h.acked && !late {
			return false
		}
		h.fall(now)
		return false
	case down:
		if h.state.peripheral&busMaster != 0 && !late || now.Sub(h.since) < resetHold {
			return false
		}
		h.phase = still
	case still:
		switch {
		case h.shown == h.want:
			return false
		case h.shown.Power == On:
			if h.state.wires&channelUp == channelUp {
				h.wire(groupWarn, told(resetWarning, resetWarning))
				h.phase, h.since = warned, now
				return true
			}
			h.fall(now)
			return false
		case h.shown.Power == Starting && (h.want.Power == Off || h.want.Cycles != h.shown.Cycles):
			// During a reset, SUS_STAT is still high.
			h.wire(groupReset, told(susStat, 0), groupSleep, told(sleepS3, 0), groupSleep, told(sleepS4, 0),
				groupSleep, told(sleepS5, 0))
			h.shown = Computer{Off, h.want.Resets, h.want.Cycles}
		default:
			from := h.shown.Power
			h.shown = h.want
			if groups := raised(from, h.want.Power); len(groups) > 0 {
				h.wire(groups...)
			}
			if h.want.Power == On {
				h.release(now)
			}
		}
	}
	if h.phase == still && h.shown == h.want {
		h.tell()
	}
	return true
}

// fall starts a reset. It also takes the power away if the server is to be off or its power is cycled. The reset clears the
// warning too.
func (h *Host) fall(now time.Time) {
	h.phase, h.since, h.acked = down, now, false
	if h.want.Power != Off && h.want.Cycles == h.shown.Cycles {
		h.wire(groupReset, told(platformReset, 0))
		h.shown = Computer{Starting, h.want.Resets, h.want.Cycles}
		return
	}
	h.wire(groupReset, told(susStat, 0), groupReset, told(platformReset, 0),
		groupSleep, told(sleepS3, 0), groupSleep, told(sleepS4, 0), groupSleep, told(sleepS5, 0))
	h.shown = Computer{Off, h.want.Resets, h.want.Cycles}
}
