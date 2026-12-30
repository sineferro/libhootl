// SPDX-License-Identifier: BSD-3-Clause

package i2c

import (
	"encoding/binary"
	"maps"
	"math"
	"slices"
	"sync"
)

// Reading names a value that a power part measures. It is an index into the arrays of PMBusState.
type Reading int

// The readings of a power part.
const (
	VIN      Reading = iota // input voltage, in volts
	VOUT                    // output voltage, in volts
	IOUT                    // output current, in amperes
	PIN                     // input power, in watts
	TEMP                    // temperature, in degrees Celsius
	Readings                // how many readings there are
)

// PMBusState is what a power part shows. The zero value is a part whose output is off and which gives no reading.
type PMBusState struct {
	On    bool // its output is on
	Value [Readings]float64
	Valid [Readings]bool // the part refuses to give a reading that is not valid
}

// The PMBus commands that the parts answer.
const (
	cmdOperation   = 0x01
	cmdClearFaults = 0x03
	cmdCapability  = 0x19
	cmdVoutMode    = 0x20
	cmdVoutOVWarn  = 0x42
	cmdVoutUVWarn  = 0x43
	cmdVoutUVFault = 0x44
	cmdIoutOCFault = 0x46
	cmdIoutOCWarn  = 0x4a
	cmdOTFault     = 0x4f
	cmdOTWarn      = 0x51
	cmdUTWarn      = 0x52
	cmdVinOVFault  = 0x55
	cmdVinOVWarn   = 0x57
	cmdVinUVWarn   = 0x58
	cmdVinUVFault  = 0x59
	cmdPinWarn     = 0x6b
	cmdStatusByte  = 0x78
	cmdStatusWord  = 0x79
	cmdStatusVout  = 0x7a
	cmdStatusIout  = 0x7b
	cmdStatusInput = 0x7c
	cmdStatusTemp  = 0x7d
	cmdStatusCML   = 0x7e
	cmdReadVin     = 0x88
	cmdReadVout    = 0x8b
	cmdReadIout    = 0x8c
	cmdReadTemp    = 0x8d
	cmdReadPin     = 0x97
	cmdRevision    = 0x98
	cmdMFRID       = 0x99
	cmdMFRModel    = 0x9a

	// Vendor registers, which the drivers of the chips read.
	cmdEFuseConfig  = 0xc4
	cmdConfig       = 0xd3
	cmdSenseConfig  = 0xd4
	cmdCurrentRange = 0xd5
	cmdConfigOne    = 0xf2
)

// The status registers, as indexes into PMBus.status, and some of their bits.
const (
	statusVout = iota
	statusIout
	statusInput
	statusTemp
	statusCML
	statusRegs

	bitInvalidCommand = 0x80
	bitPECFailed      = 0x20

	// capability is the CAPABILITY register of every chip: packet error checking, a 1 MHz bus and an alert.
	capability = 0xd0

	// rangeHigh is a bit of the first configuration register of an LTC4287. It selects the input range of 102.4 V.
	rangeHigh = 0x02

	revision13 = 0x33 // PMBus 1.3; a driver then clears a status bit by writing it back
)

// direct has the coefficients of PMBus's direct format. A register holds (value*m + b) * 10^r.
type direct struct {
	m, b, r int
}

// limit is a limit register: the reading that it is for, whether it is a lower limit, and the status bit that is set when the
// reading is past it.
type limit struct {
	cmd     byte
	reading Reading
	below   bool
	status  int
	bit     byte
}

// All limits that a part may have.
var limits = [...]limit{
	{cmdVoutOVWarn, VOUT, false, statusVout, 0x40},
	{cmdVoutUVWarn, VOUT, true, statusVout, 0x20},
	{cmdVoutUVFault, VOUT, true, statusVout, 0x10},
	{cmdIoutOCFault, IOUT, false, statusIout, 0x80},
	{cmdIoutOCWarn, IOUT, false, statusIout, 0x20},
	{cmdOTFault, TEMP, false, statusTemp, 0x80},
	{cmdOTWarn, TEMP, false, statusTemp, 0x40},
	{cmdUTWarn, TEMP, true, statusTemp, 0x20},
	{cmdVinOVFault, VIN, false, statusInput, 0x80},
	{cmdVinOVWarn, VIN, false, statusInput, 0x40},
	{cmdVinUVWarn, VIN, true, statusInput, 0x20},
	{cmdVinUVFault, VIN, true, statusInput, 0x10},
	{cmdPinWarn, PIN, false, statusInput, 0x01},
}

// pmbusCommand is a command that a part has: what a read of it gives, and what a write does.
type pmbusCommand struct {
	code  byte
	read  func() []byte     // nil if there is nothing to read
	write func(data []byte) // nil if it cannot be written
	size  int               // how many bytes of data a write has
	least int               // a write of fewer bytes has no effect
}

// pmbusChip describes a chip.
type pmbusChip struct {
	maker, model string
	voutMode     byte
	vendor       map[byte]uint16 // the vendor registers and their values at the start
	writable     map[byte]bool   // the vendor registers that the firmware can write
	scale        [Readings]direct
	// perShunt marks the readings whose m is to be multiplied by the board's shunt resistor, in micro-ohms.
	perShunt [Readings]bool
	// lowRange has the m of the readings that change when the firmware clears rangeBit in rangeReg. 0 means no change.
	rangeReg byte
	rangeBit uint16
	lowRange [Readings]int
	// limits has the limit registers of the chip. The value says whether a reading equal to the limit counts as past it.
	limits map[byte]bool
	// otWarn and otFault are the temperature limits at the start. All other limits start so that no reading is past them.
	otWarn, otFault uint16
	// reserved has the reserved bits of each status register, which are never set.
	reserved [statusRegs]byte
}

// powerChips has the chips by name. They follow the data sheets, as Linux's drivers read them.
var powerChips = map[string]pmbusChip{
	"mp5990": {maker: "MPS", model: "MP5990", voutMode: 0x17, vendor: map[byte]uint16{cmdEFuseConfig: 0},
		scale: [Readings]direct{VIN: {32, 0, 0}, VOUT: {32, 0, 0}, IOUT: {16, 0, 0}, PIN: {1, 0, 0}, TEMP: {1, 0, 0}},
		// By its data sheet, a reading equal to the limit is not past it.
		limits: map[byte]bool{cmdIoutOCFault: false, cmdIoutOCWarn: false, cmdOTFault: false, cmdOTWarn: false,
			cmdVinOVFault: false, cmdVinOVWarn: false, cmdVinUVWarn: false},
		otWarn: 110, otFault: 125},
	// Its configuration registers are 0, which selects a shunt of 200 micro-ohms and the first range.
	"xdp710": {maker: "Infineon", model: "XDP710", voutMode: 0x40,
		vendor: map[byte]uint16{cmdConfig: 0, cmdSenseConfig: 0, cmdCurrentRange: 0},
		scale: [Readings]direct{VIN: {4653, 0, -2}, VOUT: {4653, 0, -2}, IOUT: {4633, 0, -2}, PIN: {842, 0, -2},
			TEMP: {52, 14321, -1}},
		// Its data sheet says for each limit whether a reading equal to it counts.
		limits: map[byte]bool{cmdVoutOVWarn: false, cmdVoutUVWarn: true, cmdVoutUVFault: false, cmdIoutOCWarn: false,
			cmdOTFault: false, cmdOTWarn: false, cmdVinOVFault: true, cmdVinOVWarn: true, cmdVinUVWarn: true,
			cmdVinUVFault: true, cmdPinWarn: false},
		otWarn: 0x0fff, otFault: 0x0fff, reserved: [statusRegs]byte{statusVout: 0x40, statusInput: 0x01}},
	"ltc4287": {maker: "LTC", model: "LTC4287", voutMode: 0x40, vendor: map[byte]uint16{cmdConfigOne: rangeHigh},
		scale:    [Readings]direct{VIN: {32, 0, 1}, VOUT: {32, 0, 1}, IOUT: {1024, 0, -3}, PIN: {1, 0, -2}, TEMP: {1, 273, 0}},
		perShunt: [Readings]bool{IOUT: true, PIN: true},
		rangeReg: cmdConfigOne, rangeBit: rangeHigh, lowRange: [Readings]int{VIN: 128, VOUT: 128, PIN: 4},
		// Its data sheet describes the comparison only for the input power. For temperatures this follows the Linux driver,
		// which counts a reading equal to the limit.
		limits: map[byte]bool{cmdVoutOVWarn: false, cmdVoutUVWarn: false, cmdIoutOCWarn: false, cmdOTFault: true,
			cmdOTWarn: true, cmdUTWarn: true, cmdVinOVWarn: false, cmdVinUVWarn: false, cmdPinWarn: false},
		otWarn: math.MaxInt16, otFault: math.MaxInt16, writable: map[byte]bool{cmdConfigOne: true}},
}

// PMBus is a power part on a PMBus, an efuse or a hot-swap controller. Its output is off, and it gives no reading, until Set
// says otherwise.
//
// The firmware can write its limits, its configuration and its OPERATION register. When a reading is past a limit, the part sets
// the status bit for it. The bit stays set until the firmware clears it, and is set again if the reading is still past the
// limit. The part supports packet error codes: it checks them in writes, and adds them to reads.
type PMBus struct {
	silence

	mu      sync.Mutex
	chip    pmbusChip
	shunt   int
	address byte // the packet error code includes it
	state   PMBusState
	vendor  map[byte]uint16
	limit   [len(limits)]uint16
	oper    byte
	status  [statusRegs]byte

	cmd     *pmbusCommand // the command of the current transfer
	data    [3]byte
	n       int  // the data bytes written
	refused bool // the part refused a byte, and refuses all later bytes of the transfer
	reading bool // the transfer now reads
	out     []byte
}

// HasPMBus reports whether NewPMBus knows the chip with the given name: "mp5990", "xdp710" or "ltc4287". shunt reports whether
// the chip needs to know the board's shunt resistor.
func HasPMBus(name string) (shunt, ok bool) {
	c, ok := powerChips[name]
	return c.perShunt != [Readings]bool{}, ok
}

// NewPMBus returns a power part with the given chip. It returns false if HasPMBus does not know the chip. shunt is the board's
// shunt resistor in micro-ohms, and has no effect on a chip that does not need it. address is the part's 7-bit address on the
// bus, which its packet error codes include.
func NewPMBus(name string, shunt int, address byte) (*PMBus, bool) {
	c, ok := powerChips[name]
	if !ok {
		return nil, false
	}
	p := &PMBus{chip: c, shunt: shunt, address: address, vendor: maps.Clone(c.vendor), oper: 0x80}
	for i, l := range limits {
		switch l.cmd {
		case cmdOTWarn:
			p.limit[i] = c.otWarn
		case cmdOTFault:
			p.limit[i] = c.otFault
		default:
			p.limit[i] = unset(l)
		}
	}
	return p, true
}

// unset is the value of a limit that no reading can be past.
func unset(l limit) uint16 {
	if l.below {
		return 0
	}
	return math.MaxInt16
}

// encode converts a value to the direct format. It rounds, and limits the result to 16 bits.
func encode(v float64, c direct) uint16 {
	y := v*float64(c.m) + float64(c.b)
	if c.r >= 0 {
		y *= math.Pow10(c.r)
	} else {
		y /= math.Pow10(-c.r)
	}
	y = max(math.MinInt16, min(math.MaxInt16, math.Round(y)))
	return uint16(int16(y)) //nolint:gosec // within the field
}

// Set changes what the part shows, and compares the new readings with the limits.
func (p *PMBus) Set(s PMBusState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state = s
	p.compare()
}

// register returns a reading as its register holds it, or false if the reading is not valid.
func (p *PMBus) register(r Reading) (uint16, bool) {
	v := p.state.Value[r]
	if !p.state.Valid[r] || math.IsNaN(v) {
		return 0, false
	}
	d := p.chip.scale[r]
	if p.vendor[p.chip.rangeReg]&p.chip.rangeBit == 0 && p.chip.lowRange[r] != 0 {
		d.m = p.chip.lowRange[r]
	}
	if p.chip.perShunt[r] {
		d.m *= p.shunt
	}
	return encode(v, d), true
}

// compare sets the status bit of each limit that a reading is past. A reading equal to the limit counts if the chip says so, but
// never for a limit that is unset. It compares registers and not values. That works because in the direct format a greater value
// never has a lesser register.
func (p *PMBus) compare() {
	for i, l := range limits {
		inclusive, has := p.chip.limits[l.cmd]
		v, ok := p.register(l.reading)
		if !has || !ok {
			continue
		}
		past := int16(v) > int16(p.limit[i]) //nolint:gosec // signed registers
		if l.below {
			past = int16(v) < int16(p.limit[i]) //nolint:gosec // signed registers
		}
		if past || inclusive && v == p.limit[i] && p.limit[i] != unset(l) {
			p.status[l.status] |= l.bit &^ p.chip.reserved[l.status]
		}
	}
}

// summed lists bits of STATUS_WORD. Each is set if any of the bits of mask is set in the status register reg.
var summed = []struct {
	reg  int
	mask byte
	bit  int
}{{statusVout, 0xff, 15}, {statusIout, 0xff, 14}, {statusInput, 0xff, 13}, {statusTemp, 0xff, 2}, {statusCML, 0xff, 1},
	{statusIout, 0x80, 4}, {statusInput, 0x10, 3}}

// word returns STATUS_WORD, a summary of the status registers and of whether the output is on.
func (p *PMBus) word() uint16 {
	var w uint16
	for _, s := range summed {
		if p.status[s.reg]&s.mask != 0 {
			w |= 1 << s.bit
		}
	}
	if !p.state.On {
		w |= 1<<11 | 1<<6 // POWER_GOOD#, OFF
	}
	return w
}

var readings = map[byte]Reading{cmdReadVin: VIN, cmdReadVout: VOUT, cmdReadIout: IOUT, cmdReadPin: PIN, cmdReadTemp: TEMP}

// command returns the command with the given code, or nil if the part does not have it.
func (p *PMBus) command(code byte) *pmbusCommand {
	constant := func(b ...byte) *pmbusCommand { return &pmbusCommand{read: func() []byte { return b }} }
	text := func(s string) *pmbusCommand { return constant(append([]byte{byte(len(s))}, s...)...) } //nolint:gosec // at most 32
	switch code {
	case cmdOperation:
		return &pmbusCommand{read: func() []byte { return []byte{p.oper} }, write: func(b []byte) { p.oper = b[0] },
			size: 1, least: 1}
	case cmdClearFaults:
		return &pmbusCommand{write: func([]byte) { p.status = [statusRegs]byte{} }}
	case cmdCapability:
		return constant(capability)
	case cmdVoutMode:
		return constant(p.chip.voutMode)
	case cmdRevision:
		return constant(revision13)
	case cmdMFRID:
		return text(p.chip.maker)
	case cmdMFRModel:
		return text(p.chip.model)
	case cmdStatusByte:
		return &pmbusCommand{read: func() []byte { return word(p.word())[:1] }, write: p.clearSummed, size: 1, least: 1}
	case cmdStatusWord: // drivers may write only its low byte
		return &pmbusCommand{read: func() []byte { return word(p.word()) }, write: p.clearSummed, size: 2, least: 1}
	case cmdStatusVout, cmdStatusIout, cmdStatusInput, cmdStatusTemp, cmdStatusCML: // writing a bit clears it
		status := &p.status[code-cmdStatusVout]
		return &pmbusCommand{read: func() []byte { return []byte{*status} }, write: func(b []byte) { *status &^= b[0] },
			size: 1, least: 1}
	case cmdReadVin, cmdReadVout, cmdReadIout, cmdReadPin, cmdReadTemp:
		return &pmbusCommand{read: func() []byte { v, _ := p.register(readings[code]); return word(v) }}
	}
	if _, has := p.chip.limits[code]; has {
		limit := &p.limit[slices.IndexFunc(limits[:], func(l limit) bool { return l.cmd == code })]
		return &pmbusCommand{read: func() []byte { return word(*limit) },
			write: func(b []byte) { *limit = binary.LittleEndian.Uint16(b) }, size: 2, least: 2}
	}
	if _, has := p.vendor[code]; !has {
		return nil
	}
	c := &pmbusCommand{read: func() []byte { return word(p.vendor[code]) }}
	if p.chip.writable[code] {
		c.write, c.size, c.least = func(b []byte) { p.vendor[code] = binary.LittleEndian.Uint16(b) }, 2, 2
	}
	return c
}

func word(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }

// Start implements Device. A start to write forgets the last transfer, which may have been cut off without a stop.
func (p *PMBus) Start(read bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.on.Load() {
		return false
	}
	p.reading = read
	if !read {
		p.cmd, p.n, p.refused = nil, 0, false
		return true
	}
	p.out = p.answer()
	return true
}

// Write implements Device. The first byte of a transfer is the command. The part refuses a command that it does not have, and one
// for a reading that is not valid. Later bytes are the data, and then an optional packet error code.
func (p *PMBus) Write(b byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.refused || p.reading:
		return false
	case p.cmd == nil:
		c := p.command(b)
		if c == nil {
			p.status[statusCML] |= bitInvalidCommand
			p.refused = true
			return false
		}
		if r, reads := readings[b]; reads {
			if _, ok := p.register(r); !ok {
				p.refused = true
				return false
			}
		}
		c.code, p.cmd = b, c
		return true
	case p.n > p.cmd.size || p.n == p.cmd.size && p.cmd.write == nil:
		p.refused = true
		return false
	}
	p.data[p.n] = b
	p.n++
	return true
}

// answer returns the bytes that a read of the current command gives.
func (p *PMBus) answer() []byte {
	c := p.cmd
	if c == nil || p.refused || c.read == nil {
		return nil
	}
	out := c.read()
	message := append([]byte{p.address << 1, c.code}, p.data[:p.n]...)
	message = append(append(message, p.address<<1|1), out...)
	return append(out, PEC(0, message))
}

// Read implements Device. After the last byte of the answer it returns 0xFF.
func (p *PMBus) Read() byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return next(&p.out)
}

// next removes and returns the first byte, or returns idle if there is none.
func next(out *[]byte) byte {
	if len(*out) == 0 {
		return idle
	}
	b := (*out)[0]
	*out = (*out)[1:]
	return b
}

// Stop implements Stopper. It carries out the command that was written. A write with a refused byte or a wrong
// packet error code has no effect. Neither has an incomplete one, except of STATUS_WORD, whose low byte is enough.
func (p *PMBus) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.cmd
	if c != nil && !p.reading && !p.refused {
		p.take(c)
	}
	p.cmd, p.n, p.refused, p.out = nil, 0, false, nil
}

func (p *PMBus) take(c *pmbusCommand) {
	n := p.n
	if c.write != nil && n == c.size+1 {
		n--
		if p.data[n] != PEC(PEC(0, []byte{p.address << 1, c.code}), p.data[:n]) {
			p.status[statusCML] |= bitPECFailed
			return
		}
	}
	if c.write == nil || n < c.least {
		return
	}
	c.write(p.data[:n])
	p.compare()
}

// clearSummed clears the status bits that the bits of a written STATUS_BYTE or STATUS_WORD stand for. No driver writes the high
// byte of the word, so it is ignored.
func (p *PMBus) clearSummed(written []byte) {
	for _, s := range summed {
		if uint16(written[0])&(1<<s.bit) != 0 {
			p.status[s.reg] &^= s.mask
		}
	}
}

// PEC computes the packet error code of SMBus over the bytes of a transfer, which include the address bytes. c is 0, or the
// result for the bytes before b. The code is a CRC-8 with the polynomial x^8+x^2+x+1, most significant bit first.
func PEC(c byte, b []byte) byte {
	for _, x := range b {
		c ^= x
		for range 8 {
			if c&0x80 != 0 {
				c = c<<1 ^ 0x07
			} else {
				c <<= 1
			}
		}
	}
	return c
}
