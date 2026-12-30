// SPDX-License-Identifier: BSD-3-Clause

package i2c

import (
	"math"
	"sync"
)

// The registers of the LM75, and the lowest and highest temperature in half degrees.
const (
	regTemp = iota
	regConfig
	regHyst
	regOver

	lowest  = -55 * 2
	highest = 125 * 2
	// A temperature is the upper nine bits of two bytes, in half degrees.
	half    = 0x80
	shifted = 7
)

// Sensor is an LM75 temperature sensor. It shows 0 degrees until Set gives it a temperature. The firmware can write its limits
// and its configuration. They can be read back, but have no effect.
type Sensor struct {
	silence

	mu    sync.Mutex
	temp  uint16
	conf  byte
	limit [2]uint16 // the hysteresis and the overtemperature, as the reading

	ptr     byte
	pointed bool // the next byte written selects a register
	refused bool // this transfer selected a register that does not exist
	moved   int  // bytes of the register written or read in this transfer
	snap    uint16
}

// NewSensor returns a sensor. Its limits are those of the data sheet, 75 and 80 degrees Celsius.
func NewSensor() *Sensor {
	return &Sensor{limit: [2]uint16{reading(150), reading(160)}}
}

func reading(halves int) uint16 { return uint16(halves&0x1ff) << shifted } //nolint:gosec // nine bits

// Set changes the temperature. The sensor rounds it to half a degree, and shows at least -55 and at most 125. NaN
// changes nothing.
func (s *Sensor) Set(celsius float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !math.IsNaN(celsius) {
		s.temp = reading(int(max(lowest, min(highest, math.Round(celsius*2)))))
	}
}

// Start implements Device.
func (s *Sensor) Start(read bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pointed, s.refused, s.moved = !read, false, 0
	return !s.on.Load()
}

// Write implements Device. The first byte of a transfer selects a register, and later bytes are written to it.
func (s *Sensor) Write(b byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refused {
		return false
	}
	if s.pointed {
		s.pointed = false
		if b > regOver {
			s.refused = true
			return false
		}
		s.ptr = b
		return true
	}
	n := s.moved
	s.moved++
	switch {
	case s.ptr == regConfig && n == 0:
		s.conf = b
	case s.ptr >= regHyst && n < 2:
		l := &s.limit[s.ptr-regHyst]
		if n == 0 {
			*l = uint16(b)<<8 | *l&half
		} else {
			*l = *l&0xff00 | uint16(b)&half
		}
	default:
		return false
	}
	return true
}

// Read implements Device. It returns the bytes of the selected register, again and again. Both bytes of a temperature come from
// the same moment.
func (s *Sensor) Read() byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.moved
	s.moved++
	if s.ptr == regConfig {
		return s.conf
	}
	if n%2 == 0 {
		s.snap = s.temp
		if s.ptr != regTemp {
			s.snap = s.limit[s.ptr-regHyst]
		}
		return byte(s.snap >> 8)
	}
	return byte(s.snap & 0xff)
}
