// SPDX-License-Identifier: BSD-3-Clause

package espi

import (
	"encoding/binary"
	"io"
)

// Flash is the chipset's flash memory. Chip holds its content, Size bytes from offset 0. The host reads and writes Chip while
// Serve runs. Others may read it at the same time.
type Flash struct {
	Chip interface {
		io.ReaderAt
		io.WriterAt
	}
	Size int64
}

// The cycle types of the flash channel. The first three are requests of the firmware, and the others are the host's answers.
// Drivers know only this one code for a failure.
const (
	cycleRead   = 0x00
	cycleWrite  = 0x01
	cycleErase  = 0x02
	cycleDone   = 0x06
	cycleData   = 0x0f
	cycleFailed = 0x0c
)

const (
	flashPrefix = 8 // the number of the message, and that of the request that it completes
	addressSize = 4
	maxAccess   = 4096
)

// The fields of the flash channel's configuration register.
const (
	flashPayload uint32 = 7 << 8
	flashOfBMC   uint32 = 1 << 11 // the flash is the controller's and not the chipset's
	flashRead    uint32 = 7 << 12
	flashErase   uint32 = 7 << 2
	eraseSizes   uint32 = 3 << 2 // blocks of 4 KiB and of 64 KiB
)

// flashConfig enables the channel for the chipset's flash. was is the value of the register before, which says what the
// controller supports. The highest payload size of the bus is 256 bytes, which has the code 3.
func flashConfig(was uint32) frame {
	kept := was &^ (channelReady | flashPayload | flashOfBMC | flashRead | flashErase)
	return configure(regFlash, kept|channelEnable|min(was>>5&7, 3)<<8|flashRead|eraseSizes)
}

// eraseBlocks has the size of an erase, by the code that a request has as its length.
var eraseBlocks = map[int]int64{1: 4 << 10, 2: 64 << 10, 4: 128 << 10, 5: 256 << 10}

// access is a request of the firmware for the flash.
type access struct {
	number []byte // of the message
	cycle  byte
	tag    byte  // in the upper half, as in the packet
	at, n  int64 // the offset and the size
	data   []byte
}

// parseAccess reads the request in a message. It returns false if the protocol does not allow the request. An erase is always for
// the whole block around its address, as in a real chip. If the size code is unknown, n is 0.
func parseAccess(body []byte) (access, bool) {
	packet := body[flashPrefix:]
	if len(packet) < packetHeader+addressSize {
		return access{}, false
	}
	length := int(packet[1]&0x0f)<<8 | int(packet[2])
	a := access{number: body[:4], cycle: packet[0], tag: packet[1] & 0xf0, data: packet[packetHeader+addressSize:],
		at: int64(binary.BigEndian.Uint32(packet[packetHeader:])), n: int64(length)}
	if length == 0 {
		a.n = maxAccess
	}
	switch a.cycle {
	case cycleRead:
		return a, len(a.data) == 0
	case cycleWrite:
		return a, int64(len(a.data)) == a.n
	case cycleErase:
		a.n = eraseBlocks[length]
		a.at -= a.at % max(a.n, 1)
		return a, len(a.data) == 0
	}
	return access{}, false
}

// complete returns the answer to a. The number of the message is still to be set.
func (a access) complete(cycle byte, data []byte) []byte {
	body := append(make([]byte, 4, flashPrefix+packetHeader+len(data)), a.number...)
	body = append(body, cycle, a.tag|byte(len(data)>>8&0x0f), byte(len(data))) //nolint:gosec // the length's 12 bits
	return append(body, data...)
}

// do carries out a and returns the answer. The error is that of Chip. As in a real chip, a write only clears bits and an erase
// sets them all. Doing either twice is therefore harmless.
func (f *Flash) do(a access) ([]byte, error) {
	if a.n == 0 || a.at+a.n > f.Size {
		return a.complete(cycleFailed, nil), nil
	}
	buf := make([]byte, min(a.n, maxAccess))
	var err error
	switch a.cycle {
	case cycleErase:
		for i := range buf {
			buf[i] = 0xff
		}
		for done := int64(0); done < a.n && err == nil; done += maxAccess {
			_, err = f.Chip.WriteAt(buf, a.at+done)
		}
	default:
		_, err = f.Chip.ReadAt(buf, a.at)
		if err != nil {
			break
		}
		if a.cycle == cycleRead {
			return a.complete(cycleData, buf), nil
		}
		for i := range buf {
			buf[i] &= a.data[i]
		}
		_, err = f.Chip.WriteAt(buf, a.at)
	}
	if err != nil {
		return a.complete(cycleFailed, nil), err
	}
	return a.complete(cycleDone, nil), nil
}

// requested handles a request for the flash. access carries it out.
func (h *Host) requested(body []byte) error {
	a, ok := parseAccess(body)
	if !ok || h.cfg.Flash == nil {
		return errWrong
	}
	k, err := h.link.take(flashChannel, body)
	if err != nil {
		return err
	}
	h.say(k)
	h.request = &a
	return nil
}

// access carries out a request for the flash.
func (h *Host) access(a access) {
	done, err := h.cfg.Flash.do(a)
	if err != nil {
		h.log("the chipset's flash could not be read or written: the firmware's request for it failed")
	}
	h.mu.Lock()
	h.completion = done
	h.mu.Unlock()
}
