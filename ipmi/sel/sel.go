// SPDX-License-Identifier: BSD-3-Clause

// Package sel is the records of the system event log of IPMI, and what one says of an event.
package sel

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"time"
)

// Record is a record of the system event log, as Get SEL Entry gives it.
type Record [16]byte

const (
	eventRecord   = 0x02
	untimed       = 0xe0 // from here on the record types of OEMs that have no timestamp
	eventRevision = 0x04 // of the messages of IPMI v1.5 and v2.0
)

const (
	lastTime = math.MaxUint32 - 1
	noTime   = math.MaxUint32
)

// OfEvent says whether the record is of the type of an event, 02h, the only one that the specification defines. A log may keep
// records of OEMs too, of the types C0h to FFh.
func (r Record) OfEvent() bool { return r[2] == eventRecord }

// timed says whether the record has a timestamp. Those of an OEM's from E0h on have bytes of the OEM there.
func (r Record) timed() bool { return r[2] < untimed }

// Logged is the record as the log holds it, under an id and at a time. A record of a type without a timestamp, E0h to FFh, gets
// the id alone.
func (r Record) Logged(id uint16, at time.Time) Record {
	if r.timed() {
		binary.LittleEndian.PutUint32(r[3:], Timestamp(at))
	}
	return r.Under(id)
}

// Under is the record under an id.
func (r Record) Under(id uint16) Record {
	binary.LittleEndian.PutUint16(r[:], id)
	return r
}

// ID is the id of the record.
func (r Record) ID() uint16 { return binary.LittleEndian.Uint16(r[:]) }

// Time is when the record was logged, as Timed has it, and whether it says so. A record of a type E0h to FFh does not.
func (r Record) Time() (time.Time, bool) {
	if !r.timed() {
		return time.Time{}, false
	}
	return Timed(binary.LittleEndian.Uint32(r[3:]))
}

// Timestamp is t in the seconds that IPMI counts, the nearest that it can say, and for the zero Time that there is none.
func Timestamp(t time.Time) uint32 {
	if t.IsZero() {
		return noTime
	}
	return uint32(min(max(t.Unix(), 0), lastTime)) //nolint:gosec // within it
}

// Timed is the time that a timestamp says, and whether it says one: a date, or, where the
// controller's clock was not set, a count since its start.
func Timed(stamp uint32) (time.Time, bool) { return time.Unix(int64(stamp), 0).UTC(), stamp != noTime }

// Event is what a record of an event says, but for its id and its time.
type Event struct {
	Generator                           uint16 // its first byte the low one
	SensorType, SensorNumber, EventType uint8
	Deassert                            bool
	Data                                [3]byte
}

const (
	deassertion    = 0x80
	thresholdEvent = 0x01
	messageAt      = 12 // where a record has what a MessageId is of
)

// Record is the record of the event, of no id and no time yet. An EventType is of 7 bits.
func (e Event) Record() Record {
	r := Record{2: eventRecord, 9: eventRevision, 10: e.SensorType, 11: e.SensorNumber, 12: e.EventType &^ deassertion,
		13: e.Data[0], 14: e.Data[1], 15: e.Data[2]}
	binary.LittleEndian.PutUint16(r[7:], e.Generator)
	if e.Deassert {
		r[12] |= deassertion
	}
	return r
}

// Event is what the record says, which is one of an event.
func (r Record) Event() Event {
	return Event{Generator: binary.LittleEndian.Uint16(r[7:]), SensorType: r[10], SensorNumber: r[11],
		EventType: r[12] &^ deassertion, Deassert: r[12]&deassertion != 0, Data: [3]byte(r[13:])}
}

// Crossing is e as the event of a sensor whose reading passed a threshold, or where e is a Deassert came back past it. threshold
// is the number of the threshold's bit in what records.Full.Compare gives: 0 to 2 for the lower non-critical, critical and
// non-recoverable one, which the reading goes below, and 3 to 5 for the upper ones, which it goes above. The data has the raw
// values of the reading and of the threshold.
func (e Event) Crossing(threshold int, reading, limit uint8) Event {
	const readingAndThreshold = 0x50 // what the two bytes after the offset are
	offset := 2 * threshold
	if threshold >= 3 {
		offset++
	}
	e.EventType = thresholdEvent
	e.Data = [3]byte{readingAndThreshold | uint8(offset&0x0f), reading, limit}
	return e
}

// MessageID is what DMTF's MessageId has of a record of the event: 0x and its last four bytes, the type, the direction and the
// data.
func (e Event) MessageID() string {
	r := e.Record()
	return fmt.Sprintf("0x%x", r[messageAt:])
}

// EventOfMessage is the event as far as a MessageId says it, which MessageID wrote or another in either case of digit.
func EventOfMessage(id string) (Event, bool) {
	var r Record
	b, ok := hexOf(id, len(r)-messageAt)
	if !ok {
		return Event{}, false
	}
	copy(r[messageAt:], b)
	return r.Event(), true
}

// EntryCode is the word of DMTF for what the event says happened. One that has no word but its direction has that.
func (e Event) EntryCode() string {
	const offset = 0x0f
	if n := int(e.Data[0] & offset); e.EventType == thresholdEvent && n < len(thresholdCodes) && !e.Deassert {
		return thresholdCodes[n]
	}
	if e.Deassert {
		return "Deassert"
	}
	return "Assert"
}

// thresholdCodes are the events of a sensor with thresholds, by their offsets.
var thresholdCodes = []string{"Lower Non-critical - going low", "Lower Non-critical - going high", "Lower Critical - going low",
	"Lower Critical - going high", "Lower Non-recoverable - going low", "Lower Non-recoverable - going high",
	"Upper Non-critical - going low", "Upper Non-critical - going high", "Upper Critical - going low",
	"Upper Critical - going high", "Upper Non-recoverable - going low", "Upper Non-recoverable - going high"}

// sensorTypes are DMTF's words for the types of a sensor, by the codes of IPMI. It has one word for both watchdogs.
var sensorTypes = []string{1: "Temperature", 2: "Voltage", 3: "Current", 4: "Fan", 5: "Physical Chassis Security",
	6: "Platform Security Violation Attempt", 7: "Processor", 8: "Power Supply / Converter", 9: "PowerUnit",
	10: "CoolingDevice", 11: "Other Units-based Sensor", 12: "Memory", 13: "Drive Slot/Bay", 14: "POST Memory Resize",
	15: "System Firmware Progress", 16: "Event Logging Disabled", 17: "Watchdog", 18: "System Event",
	19: "Critical Interrupt", 20: "Button/Switch", 21: "Module/Board", 22: "Microcontroller/Coprocessor",
	23: "Add-in Card", 24: "Chassis", 25: "ChipSet", 26: "Other FRU", 27: "Cable/Interconnect", 28: "Terminator",
	29: "SystemBoot/Restart", 30: "Boot Error", 31: "BaseOSBoot/InstallationStatus", 32: "OS Stop/Shutdown",
	33: "Slot/Connector", 34: "System ACPI PowerState", watchdog2: "Watchdog", 36: "Platform Alert",
	37: "Entity Presence", 38: "Monitor ASIC/IC", 39: "LAN", 40: "Management Subsystem Health", 41: "Battery",
	42: "Session Audit", 43: "Version Change", 44: "FRUState"}

const watchdog2 = 35

// SensorTypeName is DMTF's word for a type of sensor, and whether it has one.
func SensorTypeName(code uint8) (string, bool) {
	if code == 0 || int(code) >= len(sensorTypes) {
		return "", false
	}
	return sensorTypes[code], true
}

// SensorTypeOf is the code of a type of sensor that DMTF's word or a byte in hex, as 0xc1, names. Watchdog is that of the
// watchdog of IPMI v1.5 and later.
func SensorTypeOf(name string) (uint8, bool) {
	if code, ok := hexOf(name, 1); ok {
		return code[0], true
	}
	if name == sensorTypes[watchdog2] {
		return watchdog2, true
	}
	n := slices.Index(sensorTypes, name)
	return uint8(max(n, 0)), n > 0 //nolint:gosec // an index of few words
}

// GeneratorOf is the generator that DMTF's GeneratorId names, as 0x0120, its first byte the high one.
func GeneratorOf(text string) (uint16, bool) {
	b, ok := hexOf(text, 2)
	if !ok {
		return 0, false
	}
	return binary.BigEndian.Uint16(b), true
}

// hexOf is the number of so many bytes that text writes as 0x and two digits a byte, its first byte the high one.
func hexOf(text string, size int) ([]byte, bool) {
	if len(text) != 2+2*size || text[0] != '0' || text[1]|0x20 != 'x' {
		return nil, false
	}
	b, err := hex.DecodeString(text[2:])
	if err != nil {
		return nil, false
	}
	return b, true
}
