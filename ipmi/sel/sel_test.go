// SPDX-License-Identifier: BSD-3-Clause

package sel_test

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/ipmi/sel"
)

// The records are worked out by hand from the tables of the IPMI specification.
func TestEvent(t *testing.T) {
	t.Parallel()
	at := time.Unix(0x5a6b7c8d, 999)
	for _, c := range []struct {
		event      sel.Event
		want, code string
	}{
		{sel.Event{Generator: 0x0120, SensorType: 0x22, SensorNumber: 0x41, EventType: 0x6f, Data: [3]byte{6, 0xa1, 0xb2}},
			"3412028d7c6b5a20010422416f06a1b2", "Assert"},
		{sel.Event{Generator: 0x0041, SensorType: 1, SensorNumber: 0xff, EventType: 1, Deassert: true,
			Data: [3]byte{0x57, 0xff, 0xff}}, "3412028d7c6b5a41000401ff8157ffff", "Deassert"},
		{sel.Event{SensorType: 1, EventType: 1, Data: [3]byte{0x5b}}, "3412028d7c6b5a0000040100015b0000",
			"Upper Non-recoverable - going high"},
		{sel.Event{SensorType: 1, EventType: 1, Data: [3]byte{0x0c}}, "3412028d7c6b5a0000040100010c0000", "Assert"},
		{sel.Event{SensorType: 7, EventType: 3, Data: [3]byte{1}}, "3412028d7c6b5a000004070003010000", "Assert"},
	} {
		r := c.event.Record()
		if got := r.Logged(0x1234, at); hex.EncodeToString(got[:]) != c.want || got.ID() != 0x1234 || got.Event() != c.event {
			t.Errorf("%+v is the record %x, want %s, and back", c.event, got, c.want)
		}
		if got := c.event.EntryCode(); got != c.code {
			t.Errorf("%+v has the entry code %q, want %q", c.event, got, c.code)
		}
	}
}

// The records are worked out by hand from the tables of the IPMI specification: a temperature of half a degree a step passes 90
// at 95, and is back at 61.5.
func TestCrossing(t *testing.T) {
	t.Parallel()
	sensor := sel.Event{Generator: 0x0020, SensorType: 1, SensorNumber: 0x30}
	up, back := sensor.Crossing(4, 190, 180).Record(), sel.Event{Generator: 0x0020, SensorType: 1, SensorNumber: 0x30,
		Deassert: true}.Crossing(4, 123, 180).Record()
	at := time.Date(2026, 3, 4, 12, 0, 5, 0, time.UTC)
	up, back = up.Logged(1, at), back.Logged(2, at.Add(61*time.Second))
	if got, want := fmt.Sprintf("%x %x", up, back),
		"010002c51ea869200004013001"+"59beb4 "+"020002021fa8692000040130"+"81597bb4"; got != want {
		t.Errorf("the records are\n%s, want\n%s", got, want)
	}
	for threshold, want := range []string{"Lower Non-critical - going low", "Lower Critical - going low",
		"Lower Non-recoverable - going low", "Upper Non-critical - going high", "Upper Critical - going high",
		"Upper Non-recoverable - going high"} {
		if got := sensor.Crossing(threshold, 1, 2); got.EntryCode() != want || got.Data[0]>>4 != 5 {
			t.Errorf("threshold %d is %q with the data %x, want %q", threshold, got.EntryCode(), got.Data, want)
		}
	}
}

// A record is logged under an id and a time of the log's own, whatever it came with, and is an event's by its type alone.
func TestLogged(t *testing.T) {
	t.Parallel()
	b, _ := hex.DecodeString("eeee02a1a2a3a4b1b2b3b4b5b6b7b8b9")
	r := sel.Record(b)
	if got := r.Logged(5, time.Unix(0x04030201, 0)); hex.EncodeToString(got[:]) != "05000201020304b1b2b3b4b5b6b7b8b9" {
		t.Errorf("it is logged as %x", got)
	}
	for _, kind := range []byte{1, 3, 0xc0, 0xe0} {
		if r[2] = kind; r.OfEvent() || !(sel.Event{}).Record().OfEvent() {
			t.Errorf("type %#x is an event's, or an event's record is not", kind)
		}
	}
}

// The record types from E0h on have bytes of the OEM where others have their timestamp.
func TestRecordsWithoutATime(t *testing.T) {
	t.Parallel()
	for kind, timed := range map[byte]bool{0x02: true, 0xbf: true, 0xc0: true, 0xdf: true, 0xe0: false, 0xff: false} {
		r := sel.Record{0, 0, kind, 1, 2, 3, 0x40, 9}
		want := r
		want[0] = 5
		if timed {
			copy(want[3:], []byte{0x44, 0x33, 0x22, 0x11})
		}
		if got := r.Logged(5, time.Unix(0x11223344, 0)); got != want {
			t.Errorf("type %#x is logged as %x, want %x", kind, got, want)
		}
		at, ok := r.Time()
		if ok != timed || timed && at.Unix() != 0x40030201 || !timed && !at.IsZero() {
			t.Errorf("type %#x has the time %v, %v", kind, at, ok)
		}
	}
}

func TestTimestamp(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		at   time.Time
		want uint32
	}{{time.Time{}, 0xffffffff}, {time.Unix(-1, 0), 0}, {time.Unix(0, 0), 0}, {time.Unix(1<<32-2, 0), 0xfffffffe},
		{time.Unix(1<<32-1, 0), 0xfffffffe}, {time.Unix(1<<40, 0), 0xfffffffe}} {
		if got := sel.Timestamp(c.at); got != c.want {
			t.Errorf("%v is the timestamp %#x, want %#x", c.at, got, c.want)
		}
	}
	if at, ok := sel.Timed(0xfffffffe); !ok || at.Unix() != 1<<32-2 {
		t.Errorf("the last timestamp is %v, %v", at, ok)
	}
	if _, ok := sel.Timed(0xffffffff); ok {
		t.Error("the timestamp of no time says one")
	}
}

func TestSensorTypes(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]uint8{"Temperature": 1, "Physical Chassis Security": 5,
		"Platform Security Violation Attempt": 6, "Add-in Card": 0x17, "Slot/Connector": 0x21, "Watchdog": 0x23,
		"FRUState": 0x2c, "0xC1": 0xc1, "0x00": 0} {
		if got, ok := sel.SensorTypeOf(name); !ok || got != want {
			t.Errorf("%s is the type %#x, %v, want %#x", name, got, ok, want)
		}
		if back, ok := sel.SensorTypeName(want); name[0] != '0' && (!ok || back != name) {
			t.Errorf("the type %#x is %q, %v, want %s", want, back, ok, name)
		}
	}
	for _, name := range []string{"", "OEM", "temperature", "0xc", "0x1c1", "c1", "0xg1", "0x+1"} {
		if got, ok := sel.SensorTypeOf(name); ok {
			t.Errorf("%q is the type %#x", name, got)
		}
	}
	for _, code := range []uint8{0, 0x2d, 0xc0} {
		if name, ok := sel.SensorTypeName(code); ok {
			t.Errorf("the type %#x is %s", code, name)
		}
	}
}

func TestGeneratorOf(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]uint16{"0x0120": 0x0120, "0X1f2E": 0x1f2e, "0xFFFF": 0xffff, "0x0000": 0} {
		if got, ok := sel.GeneratorOf(text); !ok || got != want {
			t.Errorf("%s is the generator %#x, %v, want %#x", text, got, ok, want)
		}
	}
	for _, text := range []string{"", "0x", "0x20", "0x00120", "0x012", "0120", "010120", "0x01g0", "0x+120", " 0x0120"} {
		if got, ok := sel.GeneratorOf(text); ok || got != 0 {
			t.Errorf("%q is the generator %#x, %v", text, got, ok)
		}
	}
}

func TestMessageID(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]sel.Event{
		"0x6f06a1b2": {EventType: 0x6f, Data: [3]byte{6, 0xa1, 0xb2}},
		"0X81A1b2C3": {EventType: 1, Deassert: true, Data: [3]byte{0xa1, 0xb2, 0xc3}},
		"0x00000000": {},
	} {
		got, ok := sel.EventOfMessage(text)
		if !ok || got != want {
			t.Errorf("%s says %+v, %v, want %+v", text, got, ok, want)
		}
		got.Generator, got.SensorType, got.SensorNumber = 0x0120, 4, 0xff // which are no part of it
		if back := got.MessageID(); back != strings.ToLower(text) {
			t.Errorf("%s is written as %s", text, back)
		}
	}
	for _, text := range []string{"", "0x", "0x6f06a1", "0x6f06a1b2c3", "0x6f06a1b", "6f06a1b2", "0x6f06a1g2",
		"Synth.1.0.FanFailed"} {
		if got, ok := sel.EventOfMessage(text); ok || got != (sel.Event{}) {
			t.Errorf("%q says %+v, %v", text, got, ok)
		}
	}
}

// inHex says whether text is 0x and so many hex digits.
func inHex(text string, digits int) bool {
	return regexp.MustCompile(fmt.Sprintf(`^0[xX][0-9a-fA-F]{%d}$`, digits)).MatchString(text)
}

// A generator and a message are read from the texts that write them and from no other, and say what is written.
func FuzzInHex(f *testing.F) {
	for _, text := range []string{"0x0120", "0X1f2E", "0x20", "0x+120", "0x01g0", "0x6f06a1b2", "0X81A1b2C3", "0x6f06a1g2", "0x",
		""} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		generator, ok := sel.GeneratorOf(text)
		if ok != inHex(text, 4) || ok && !strings.EqualFold(text, fmt.Sprintf("0x%04x", generator)) || !ok && generator != 0 {
			t.Errorf("%q is the generator %#x, %v", text, generator, ok)
		}
		e, ok := sel.EventOfMessage(text)
		if ok != inHex(text, 8) || ok && e.MessageID() != strings.ToLower(text) || !ok && e != (sel.Event{}) {
			t.Errorf("%q says %+v, %v", text, e, ok)
		}
	})
}

// A name of a type of sensor is the one of its code, a byte in hex is that byte, and the name of a code names it again.
func FuzzSensorTypeOf(f *testing.F) {
	for _, name := range []string{"Temperature", "Physical Chassis Security", "Add-in Card", "Slot/Connector", "Watchdog",
		"FRUState", "0xC1", "0x00", "", "OEM", "temperature", "0xc", "0x1c1", "c1", "0xg1", "0x+1"} {
		f.Add(name, uint8(0x17))
	}
	f.Fuzz(func(t *testing.T, name string, code uint8) {
		got, ok := sel.SensorTypeOf(name)
		if !ok && got != 0 {
			t.Errorf("%q is refused with the type %#x", name, got)
		}
		if inHex(name, 2) {
			if !ok || !strings.EqualFold(name, fmt.Sprintf("0x%02x", got)) {
				t.Errorf("%q is the type %#x, %v", name, got, ok)
			}
		} else if ok {
			if word, named := sel.SensorTypeName(got); !named || word != name {
				t.Errorf("%q is the type %#x, which is %q, %v", name, got, word, named)
			}
		}
		if name == "Watchdog" && (!ok || got != 0x23) {
			t.Errorf("Watchdog is the type %#x, %v", got, ok)
		}
		if word, named := sel.SensorTypeName(code); named {
			if back, ok := sel.SensorTypeOf(word); !ok || (back != code && word != "Watchdog") {
				t.Errorf("the type %#x is %q, which is the type %#x, %v", code, word, back, ok)
			}
		}
	})
}

// An event's record says the event again but for the top bit of its type, which the record keeps as its direction, and a
// record says what an event's record of it says, whatever else it held.
func FuzzEventRecord(f *testing.F) {
	f.Add(uint16(0x0120), uint8(0x22), uint8(0x41), uint8(0x6f), false, []byte{6, 0xa1, 0xb2})
	f.Add(uint16(0x0041), uint8(1), uint8(0xff), uint8(1), true, []byte{0x57, 0xff, 0xff})
	f.Add(uint16(0), uint8(1), uint8(0), uint8(0xff), true, []byte{0x5b})
	f.Add(uint16(0xffff), uint8(7), uint8(0), uint8(0x83), false, []byte{})
	f.Fuzz(func(t *testing.T, generator uint16, kind, number, eventType uint8, deassert bool, data []byte) {
		e := sel.Event{Generator: generator, SensorType: kind, SensorNumber: number, EventType: eventType, Deassert: deassert}
		copy(e.Data[:], data)
		want := e
		want.EventType &= 0x7f
		if got := e.Record().Event(); got != want {
			t.Errorf("%+v is a record that says %+v", e, got)
		}
		var r sel.Record
		copy(r[:], append(append([]byte{}, data...), data...))
		copy(r[7:], []byte{byte(generator), byte(generator >> 8), 0, kind, number, eventType})
		ev := r.Event()
		if again := ev.Record().Event(); again != ev {
			t.Errorf("the record %x says %+v and then %+v", r, ev, again)
		}
		if back := ev.Record(); !bytes.Equal(back[7:9], r[7:9]) || !bytes.Equal(back[10:], r[10:]) {
			t.Errorf("the record %x says %+v, a record of %x", r, ev, back)
		}
	})
}
