// SPDX-License-Identifier: BSD-3-Clause

package espi

import "time"

// A request to the chipset is an SMBus block write inside an OOB message: the chipset's address, the command, a count of 1, and
// the address of who asks, with its lowest bit set. The answer is a block write to that address.
const (
	cycleOOB        = 0x21
	chipsetAddress  = 0x02
	askTemperature  = 0x01
	askClock        = 0x02
	noTemperature   = 0xff // the temperature is unknown
	maxTemperature  = 127
	clock24Hours    = 1 << 1
	packetHeader    = 3
	oobPrefix       = 4 // the message's number
	requestedLength = 4
)

// answer returns the chipset's answer to a packet from the firmware. The number of the message is still to be set. known is false
// if a chipset does not know the request. Such a request gets no answer.
func (c *Config) answer(packet []byte) (body []byte, known bool) {
	data := packet[packetHeader:]
	if packet[0] != cycleOOB || len(data) != requestedLength || data[0] != chipsetAddress || data[2] != 1 || data[3]&1 == 0 {
		return nil, false
	}
	var said []byte
	switch data[1] {
	case askTemperature:
		said = []byte{noTemperature}
		if degrees, ok := c.Temperature(); ok {
			said[0] = byte(min(max(degrees, 0), maxTemperature))
		}
	case askClock:
		said = clockBytes(c.Now().UTC())
	default:
		return nil, false
	}
	out := []byte{data[3] &^ 1, data[1], byte(len(said) + 1), chipsetAddress | 1} //nolint:gosec // 2 or 9
	out = append(out, said...)
	body = append(make([]byte, oobPrefix), cycleOOB, packet[1]&0xf0, byte(len(out))) //nolint:gosec // at most 12
	return append(body, out...), true
}

// clockBytes returns a time in the form of the chipset's clock: BCD, 24 hours, and Sunday as day 1.
func clockBytes(t time.Time) []byte {
	bcd := func(n int) byte { return byte(n/10<<4 | n%10) } //nolint:gosec // two digits
	return []byte{clock24Hours, bcd(t.Second()), bcd(t.Minute()), bcd(t.Hour()), bcd(int(t.Weekday()) + 1), bcd(t.Day()),
		bcd(int(t.Month())), bcd(t.Year() % 100)}
}
