// SPDX-License-Identifier: BSD-3-Clause

package espi

import (
	"context"
	"errors"
	"slices"
	"time"
)

var (
	// ErrReset means that the firmware restarted, or the management controller or its bus was reset, before it took the message.
	// The firmware that runs now does not have the message, so it can be sent again.
	ErrReset = errors.New("espi: a reset came before the message was taken")
	// ErrUnsure means that the connection ended while the message was on its way, and the next one did not tell what became of
	// it. The firmware may have the message. If it is sent again, it may come twice.
	ErrUnsure = errors.New("espi: it is not known whether the message was taken")
	// ErrSlow means that the management controller did not take a message in time.
	ErrSlow = errors.New("espi: the message was not taken in time")
	// ErrSize means that a message is shorter or longer than the bus allows.
	ErrSize = errors.New("espi: a message of 3 to 265 bytes is needed")
)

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
	// takeBound is how long Send waits.
	takeBound = 5 * time.Second
)

// sending is a message of a Send that is under way.
type sending struct {
	body []byte
	done chan error // gets how it ended, and has room for that if Send gave up before
}

// Send sends an out-of-band message to the firmware, and returns nil once the management controller has put it into a buffer of
// the firmware. That does not say that the firmware has read it. A message is what an SMBus write has on the wire: the target's
// address, the command, a count and so many bytes, from 3 to 265 in all. If the firmware answers, Config.Answer is given that.
//
// Several goroutines may call Send. The messages go out one at a time, each after the controller has taken the last one, in the
// order of the calls. While the firmware has no free buffer or is not ready, or no emulator is connected, Send waits, but for no
// more than 5 seconds: then it returns ErrSlow. If the connection ends while a message is under way, it goes on with the next
// connection, and the message arrives only once. In the rare case that the next one cannot tell whether it has arrived, Send
// returns ErrUnsure.
//
// After ErrSlow or the end of ctx, a message that has gone out already may still arrive, and those of later calls wait for it.
// After ErrReset it does not, so send what still matters again. After ErrUnsure that may make two of it.
func (h *Host) Send(ctx context.Context, message []byte) error {
	if !sendable(message) {
		return ErrSize
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s := h.queue(message)
	bound := h.cfg.Clock.NewTimer(takeBound)
	defer bound.Stop()
	var err error
	select {
	case err := <-s.done:
		return err
	case <-bound.C():
		err = ErrSlow
	case <-ctx.Done():
		err = ctx.Err()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case err = <-s.done: // at the last moment
	default:
	}
	h.sends = slices.DeleteFunc(h.sends, func(o *sending) bool { return o == s })
	return err
}

func (h *Host) queue(message []byte) *sending {
	s := &sending{oobMessage(0, message), make(chan error, 1)}
	h.mu.Lock()
	h.sends = append(h.sends, s)
	h.mu.Unlock()
	h.wake()
	return s
}

// finish ends the Send whose message is on its way, if there is one. The caller holds the lock.
func (h *Host) finish(err error) {
	if h.sending != nil {
		h.sending.done <- err
		h.sending = nil
	}
}

func sendable(message []byte) bool {
	return len(message) >= minOOB-oobPrefix-packetHeader && len(message) <= maxOOB-oobPrefix-packetHeader
}

// oobMessage returns a message for the firmware. Its number is still to be set. The tag is in the upper half of its byte.
func oobMessage(tag byte, data []byte) []byte {
	body := append(make([]byte, oobPrefix), cycleOOB, tag|byte(len(data)>>8), byte(len(data))) //nolint:gosec // at most 265
	return append(body, data...)
}

// answer returns the answer to a message from the firmware, which is nil if there is none. known is false if neither the chipset
// nor Answer knows the message.
func (c *Config) answer(message []byte) (answer []byte, known bool) {
	if answer, known = c.ofChipset(message); known || c.Answer == nil {
		return answer, known
	}
	return c.Answer(message)
}

// ofChipset is answer for what each chipset knows.
func (c *Config) ofChipset(data []byte) (answer []byte, known bool) {
	if len(data) != requestedLength || data[0] != chipsetAddress || data[2] != 1 || data[3]&1 == 0 {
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
	answer = []byte{data[3] &^ 1, data[1], byte(len(said) + 1), chipsetAddress | 1} //nolint:gosec // 2 or 9
	return append(answer, said...), true
}

// clockBytes returns a time in the form of the chipset's clock: BCD, 24 hours, and Sunday as day 1.
func clockBytes(t time.Time) []byte {
	bcd := func(n int) byte { return byte(n/10<<4 | n%10) } //nolint:gosec // two digits
	return []byte{clock24Hours, bcd(t.Second()), bcd(t.Minute()), bcd(t.Hour()), bcd(int(t.Weekday()) + 1), bcd(t.Day()),
		bcd(int(t.Month())), bcd(t.Year() % 100)}
}
