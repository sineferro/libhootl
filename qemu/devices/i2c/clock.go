// SPDX-License-Identifier: BSD-3-Clause

package i2c

import (
	"sync"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// The registers of the NCT3018Y. The time is in BCD, except for the weekday. The registers between seconds, minutes and hours are
// alarms. Registers from chipRegs on read as 0 and ignore writes.
const (
	regSecond  = 0x00
	regMinute  = 0x02
	regHour    = 0x04
	regWeekday = 0x06
	regDay     = 0x07
	regMonth   = 0x08
	regYear    = 0x09
	regStatus  = 0x0b
	chipRegs   = 0x0d

	battery = 0x07 // the battery is good; a driver does not trust the time without these bits
)

// Clock is a real-time clock chip, the NCT3018Y. It shows the years 2000 to 2099. Its alarm, control and clock-out registers can
// be written and read, but do nothing.
//
// The firmware sets the clock by writing the time registers in one transfer. When the transfer ends and the registers hold a
// valid time, the clock passes that time on. It ignores an invalid time, and a transfer that is cut off.
type Clock struct {
	silence

	now func() time.Time
	set func(time.Time)

	mu      sync.Mutex
	kept    [chipRegs]byte // the registers that are not the time
	file    [chipRegs]byte // all registers, as of the start of the transfer, with what it has written since
	base    time.Time      // the time at the start of the transfer
	ptr     byte
	pointed bool
	written bool // the transfer has written a time register
}

// HasClock reports whether NewClock knows the chip with the given name. Only "nct3018y" is known.
func HasClock(name string) bool { return name == "nct3018y" }

// NewClock returns the clock chip with the given name, or false if HasClock does not know it. The clock shows the time that now
// returns, and calls set with each time that the firmware writes. Neither function may wait. If now is nil, the clock shows
// the time of this computer. If set is nil, the times that the firmware writes are ignored.
func NewClock(name string, now func() time.Time, set func(time.Time)) (*Clock, bool) {
	if !HasClock(name) {
		return nil, false
	}
	if now == nil {
		now = clock.Real().Now
	}
	return &Clock{now: now, set: set}, true
}

// Start implements Device.
func (c *Clock) Start(read bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pointed, c.written, c.base = !read, false, c.now().UTC()
	c.file = c.kept
	c.file[regSecond], c.file[regMinute], c.file[regHour] = bcd(c.base.Second()), bcd(c.base.Minute()), bcd(c.base.Hour())
	c.file[regWeekday] = byte(c.base.Weekday()) //nolint:gosec // 0 to 6
	c.file[regDay], c.file[regMonth], c.file[regYear] = bcd(c.base.Day()), bcd(int(c.base.Month())), bcd(c.base.Year()%100)
	c.file[regStatus] |= battery
	return !c.on.Load()
}

// Write implements Device. The first byte of a transfer selects a register. Each later byte is written there, and selects the
// next.
func (c *Clock) Write(b byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pointed {
		c.pointed, c.ptr = false, b
		return true
	}
	at := c.ptr
	c.ptr++
	switch {
	case at >= chipRegs:
	case at == regSecond || at == regMinute || at == regHour || at >= regDay && at <= regYear:
		c.file[at], c.written = b, true
	default:
		c.kept[at] = b
	}
	return true
}

// Stop implements Stopper. It passes the new time on only here, because a driver writes a date as several bytes, and the date may
// be wrong until the last.
func (c *Clock) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.written {
		c.written = false
		c.take()
	}
}

// Repeat implements Repeater. A repeated start ends a write just as a stop does.
func (c *Clock) Repeat() { c.Stop() }

// timeBits are the bits of each time register that the chip keeps.
var timeBits = [chipRegs]byte{regSecond: 0x7f, regMinute: 0x7f, regHour: 0x3f, regDay: 0x3f, regMonth: 0x1f, regYear: 0xff}

func (c *Clock) take() {
	var v [chipRegs]int
	for at, bits := range timeBits {
		if bits == 0 {
			continue
		}
		b := c.file[at] & bits
		if b>>4 > 9 || b&0x0f > 9 {
			return
		}
		v[at] = int(b>>4)*10 + int(b&0x0f)
	}
	year, month := 2000+v[regYear], time.Month(v[regMonth])
	t := time.Date(year, month, v[regDay], v[regHour], v[regMinute], v[regSecond], 0, time.UTC)
	if t.Year() != year || t.Month() != month || t.Day() != v[regDay] || t.Hour() != v[regHour] ||
		t.Minute() != v[regMinute] || t.Second() != v[regSecond] || c.set == nil {
		return
	}
	// Keep the fraction of the second. Without it, the clock would lose time each time a driver writes.
	c.set(t.Add(c.base.Sub(c.base.Truncate(time.Second))))
}

// Read implements Device.
func (c *Clock) Read() byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b byte
	if c.ptr < chipRegs {
		b = c.file[c.ptr]
	}
	c.ptr++
	return b
}

func bcd(n int) byte { return byte(n/10<<4 | n%10) } //nolint:gosec // two digits
