// SPDX-License-Identifier: BSD-3-Clause

package i2c

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

// frames is a script as the emulator sends it: W and R are the starts, wXX a byte written (in hexadecimal), r a byte read,
// n the refusal of the last byte read and p the stop.
func frames(t testing.TB, script string) []byte {
	t.Helper()
	var out []byte
	for _, tok := range strings.Fields(script) {
		data := byte(0)
		if tok[0] == 'w' {
			v, err := strconv.ParseUint(tok[1:], 16, 8)
			if err != nil {
				t.Fatalf("script %q: %v", script, err)
			}
			data = byte(v)
		}
		out = append(out, tok[0], data)
	}
	return out
}

type duplex struct {
	io.Reader
	io.Writer
	closed bool
}

func (d *duplex) Close() error { d.closed = true; return nil }

// serve has d answer in on out, and requires that the connection is closed at its end, whatever that is.
func serve(t testing.TB, in []byte, out io.Writer, d Device) error {
	t.Helper()
	conn := &duplex{Reader: bytes.NewReader(in), Writer: out}
	err := Serve(conn, d)
	if !conn.closed {
		t.Error("the connection was left open")
	}
	return err
}

// drive plays script to d as one connection and returns what the part answered, in hexadecimal, and why the connection ended.
func drive(t testing.TB, d Device, script string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := serve(t, frames(t, script), &out, d)
	return hex.EncodeToString(out.Bytes()), err
}

// reads is n reads, as a script.
func reads(n int) string { return strings.TrimSpace(strings.Repeat("r ", n)) }

// ramp is a 256-byte image of the numbers 0 to 255, as the answers of a read of all of it give them.
func ramp() (image []byte, answered string) {
	for i := range 256 {
		image = append(image, byte(i))
	}
	return image, hex.EncodeToString(image)
}

type step struct {
	script, want string
	ends         error // what Serve gives at the end of the connection
}

type part struct {
	name  string
	build func(t *testing.T) Device
	steps []step
}

func sensorAt(c float64) func(*testing.T) Device {
	return func(*testing.T) Device { s := NewSensor(); s.Set(c); return s }
}

func eepromOf(size int, image []byte) func(*testing.T) Device {
	return func(t *testing.T) Device {
		e, ok := NewEEPROM(size)
		if !ok || (image != nil && !e.Set(image)) {
			t.Fatalf("an EEPROM of %d bytes holding %d", size, len(image))
		}
		return e
	}
}

func cpldWith(regs map[byte]byte) func(*testing.T) Device {
	return func(*testing.T) Device {
		var file [256]byte
		for at, v := range regs {
			file[at] = v
		}
		c := NewRegisters()
		c.Set(file)
		return c
	}
}

func parts() []part {
	image, answered := ramp()
	long := "000000" + strings.Repeat(answered, 2)[:600] // 300 reads of a part of 256 bytes
	cut := step{script: "W w02 w3c", want: "000000"}
	return []part{
		{"sensor temperature and pointer", sensorAt(21.5), []step{
			{script: "W w00 R r r p", want: "0000001580"},
			{script: "R r r p R r p", want: "0015800015"},
			{script: "W w00 R " + reads(5), want: "00000015801580" + "15"},
		}},
		{"sensor configuration and limits", sensorAt(21.5), []step{
			{script: "W w01 R r p", want: "00000000"},
			{script: "W w01 w10 p W w01 R r p", want: "00000000000010"},
			{script: "W w02 R r r p W w03 R r r p", want: "000000" + "4b00" + "000000" + "5000"},
			{script: "W w03 w3c w00 p W w03 R r r p", want: "000000" + "00" + "000000" + "3c00"},
			{script: "W w02 w19 wff p W w02 R r r p", want: "000000" + "00" + "000000" + "1980"},
		}},
		{"sensor refuses", sensorAt(21.5), []step{
			{script: "W w04 p", want: "0001"},
			{script: "W w00 w12 p", want: "000001"},
			{script: "W w01 w10 w11 p", want: "00000001"},
			{script: "W w02 w01 w00 w00 p", want: "0000000001"},
			{script: "W w01 p W w04 w20 w21 p W w01 R r p", want: "0000" + "00010101" + "0000" + "00" + "10"},
		}},
		{"sensor cut off", sensorAt(21.5), []step{
			cut,
			{script: "W w02 R r r p", want: "000000" + "3c00"},
			{script: "W", want: "00"},
			{script: "R r p", want: "003c"},
			{script: "W w00 R r p", want: "00000015"},
		}},
		{"sensor given no number", func(*testing.T) Device { s := NewSensor(); s.Set(1); s.Set(math.NaN()); return s }, []step{
			{script: "W w00 R r r p", want: "000000" + "0100"},
		}},
		{"eeprom reads", eepromOf(256, []byte{1, 2, 3, 4}), []step{
			{script: "W w00 R r r r r r p", want: "000000" + "01020304ff"},
			{script: "R r p", want: "00ff"},
			{script: "W w02 R r r p", want: "000000" + "0304"},
			{script: "W wfe R r r r p", want: "000000" + "ffff" + "01"},
		}},
		{"eeprom writes and pages", eepromOf(256, []byte{}), []step{
			{script: "W w10 waa wbb p W w10 R r r p", want: "00000000" + "000000" + "aabb"},
			{script: "W w06 w11 w22 w33 w44 p", want: "000000000000"},
			{script: "W w06 R r r p W w00 R r r p", want: "000000" + "1122" + "000000" + "3344"},
		}},
		{"eeprom of two address bytes", eepromOf(4096, []byte{}), []step{
			{script: "W w01 w00 w42 p W w01 w00 R r p", want: "00000000" + "00000000" + "42"},
			{script: "W w00 w1f w01 w02 p", want: "0000000000"},
			{script: "W w00 w1f R r r p", want: "00000000" + "01ff"},
			{script: "W w00 w00 R r p", want: "00000000" + "02"},
			{script: "W w0f wff w5a p W w0f wff R r r p", want: "00000000" + "00000000" + "5a02"},
		}},
		{"eeprom long read", eepromOf(256, image), []step{
			{script: "W w00 R " + reads(300), want: long},
		}},
		{"eeprom cut off", eepromOf(256, []byte{}), []step{
			{script: "W w20 wab", want: "000000"},
			{script: "R r p", want: "00ff"},
			{script: "W w20 R r p", want: "000000" + "ab"},
		}},
		{"cpld registers", cpldWith(map[byte]byte{0: 1, 2: 0x0a, 255: 0x7f}), []step{
			{script: "W w00 R r r r p", want: "000000" + "01000a"},
			{script: "W wff R r r p", want: "000000" + "7f01"},
			{script: "R r p", want: "00" + "00"},
		}},
		{"cpld refuses writes", cpldWith(nil), []step{
			{script: "W w00 w01 p", want: "000001"},
		}},
	}
}

// protocolPart is a part that refuses what its fields say, to show what is done with the rest of a transfer.
type protocolPart struct {
	refuseRead bool
	got        []string
}

func (p *protocolPart) Start(read bool) bool {
	p.got = append(p.got, fmt.Sprint("start ", read))
	return !read || !p.refuseRead
}
func (p *protocolPart) Write(b byte) bool {
	p.got = append(p.got, fmt.Sprint("write ", b))
	return true
}
func (p *protocolPart) Read() byte { p.got = append(p.got, "read"); return 0x2a }

func TestParts(t *testing.T) {
	t.Run("each part", func(t *testing.T) {
		for _, p := range parts() {
			t.Run(p.name, func(t *testing.T) {
				d := p.build(t)
				for i, s := range p.steps {
					got, ends := drive(t, d, s.script)
					if got != s.want {
						t.Errorf("step %d, %q: answered %s, want %s", i, s.script, got, s.want)
					}
					if !errors.Is(ends, s.ends) {
						t.Errorf("step %d, %q: ended with %v, want %v", i, s.script, ends, s.ends)
					}
				}
			})
		}
		t.Run("sensor rounds to a half and keeps to its range", func(t *testing.T) {
			for c, want := range map[float64]string{21.26: "1580", 21.24: "1500", 21.25: "1580", -25.5: "e680", -25.26: "e680",
				130: "7d00", -80: "c900", 0: "0000"} {
				s := NewSensor()
				s.Set(c)
				if got, _ := drive(t, s, "W w00 R r r p"); got != "000000"+want {
					t.Errorf("%v C read as %s, want %s", c, got, want)
				}
			}
		})
		t.Run("sensor holds a reading as one while a value is pushed between its bytes", func(t *testing.T) {
			s := NewSensor()
			s.Set(21.5)
			if !s.Start(false) || !s.Write(0) || !s.Start(true) {
				t.Fatal("a transfer was refused")
			}
			msb := s.Read()
			s.Set(-25.5)
			if lsb := s.Read(); msb != 0x15 || lsb != 0x80 {
				t.Errorf("read %02x%02x", msb, lsb)
			}
		})
		t.Run("a register file is set whole: a register left out of a later setting reads 0", func(t *testing.T) {
			c := cpldWith(map[byte]byte{0: 1, 1: 1})(t).(*Registers)
			c.Set([256]byte{1: 2})
			if got, _ := drive(t, c, "W w00 R r r p"); got != "000000"+"0002" {
				t.Errorf("read %s", got)
			}
		})
		t.Run("a register file read while it is set answers from the file as it was at the read's start", func(t *testing.T) {
			c := cpldWith(map[byte]byte{0: 1, 1: 1})(t).(*Registers)
			if !c.Start(false) || !c.Write(0) || !c.Start(true) {
				t.Fatal("a transfer was refused")
			}
			first := c.Read()
			c.Set([256]byte{0: 2, 1: 2})
			if second := c.Read(); first != 1 || second != 1 {
				t.Errorf("one read gave %02x%02x, want the old file throughout", first, second)
			}
			if got, _ := drive(t, c, "W w00 R r r p"); got != "000000"+"0202" {
				t.Errorf("the next read gave %s, want the new file", got)
			}
		})
		t.Run("an image that does not fit is not kept", func(t *testing.T) {
			e, ok := NewEEPROM(128)
			if !ok || !e.Set([]byte{7}) || e.Set(make([]byte, 129)) {
				t.Fatal("the bound of the image is not that of the part")
			}
			if got, _ := drive(t, e, "W w00 R r p"); got != "00000007" {
				t.Errorf("read %s", got)
			}
		})
		t.Run("a size of no 24C part", func(t *testing.T) {
			for _, size := range []int{0, 64, 300, 128 << 10} {
				if _, ok := NewEEPROM(size); ok {
					t.Errorf("a part of %d bytes", size)
				}
			}
		})
	})
}

// A part of 512 to 2048 bytes is one memory with one pointer behind several addresses.
func TestEEPROMOfSeveralAddresses(t *testing.T) {
	for size, addresses := range map[int]int{128: 1, 256: 1, 512: 2, 1024: 4, 2048: 8, 4096: 1} {
		e, ok := NewEEPROM(size)
		if !ok || len(e.Addresses()) != addresses {
			t.Errorf("a part of %d bytes is at %d addresses, want %d", size, len(e.Addresses()), addresses)
		}
		if addresses == 1 {
			continue
		}
		if got, _ := drive(t, e, "W w0f waa wbb p W w00 R r p"); got != "00000000"+"000000"+"bb" {
			t.Errorf("a part of %d bytes has no pages of 16: %s", size, got)
		}
	}
	e, _ := NewEEPROM(1024)
	image := make([]byte, 1024)
	for i := range image {
		image[i] = byte(i>>8<<4 | i&0xf)
	}
	e.Set(image)
	at := e.Addresses()
	for i, c := range []struct {
		device       Device
		script, want string
	}{
		{at[0], "W w01 R r p", "000000" + "01"},
		{at[2], "W w01 R r p", "000000" + "21"},
		{at[1], "W wfe R r r r p", "000000" + "1e1f" + "20"}, // on into the next address
		{at[0], "R r p", "00" + "21"},                        // the pointer is the part's
		{at[3], "W wff R r r p", "000000" + "3f" + "00"},     // round to the start of the part
		{at[3], "W w0e waa wbb wcc p", "0000000000"},
		{at[3], "W w0e R r r r p", "000000" + "aabb" + "30"}, // a write goes round in its page of 16
		{at[3], "W w00 R r r p", "000000" + "cc31"},
		{at[2], "W w0e R r r p", "000000" + "2e2f"},
		{e, "W w0e R r r p", "000000" + "0e0f"}, // the part itself is its first address
	} {
		if got, _ := drive(t, c.device, c.script); got != c.want {
			t.Errorf("step %d, %q: answered %s, want %s", i, c.script, got, c.want)
		}
	}
	e.SetSilent(true)
	for i, d := range at {
		if got, _ := drive(t, d, "W p R p"); got != "0101" {
			t.Errorf("address %d of a silent part answers %s", i, got)
		}
	}
}

// Every part answers from the start, and SetSilent stops and starts it without changing what it holds.
func TestSetSilent(t *testing.T) {
	watch, _ := NewRTC("nct3018y", func() time.Time { return chipStart }, nil)
	power, _ := NewPMBus("mp5990", 0, partAddress)
	for name, c := range map[string]struct {
		part interface {
			Device
			SetSilent(silent bool)
		}
		script, want string
	}{
		"a sensor":   {NewSensor(), "W w00 R r r p", "000000" + "0000"},
		"an EEPROM":  {eepromOf(256, nil)(t).(*EEPROM), "W w00 R r r p", "000000" + "ffff"},
		"registers":  {NewRegisters(), "W w00 R r r p", "000000" + "0000"},
		"a clock":    {watch, "W w00 R r r p", "000000" + "5200"},
		"power part": {power, "W w79 R r r p", "000000" + "4008"}, // off, and power is not good
	} {
		t.Run(name, func(t *testing.T) {
			answers := func(when, script, want string) {
				t.Helper()
				if got, _ := drive(t, c.part, script); got != want {
					t.Errorf("%s: %q answered %s, want %s", when, script, got, want)
				}
			}
			answers("new", c.script, c.want)
			c.part.SetSilent(true)
			answers("silent", "W p R r p", "01"+"01ff")
			c.part.SetSilent(false)
			answers("again", c.script, c.want)
		})
	}
}

func TestServe(t *testing.T) {
	t.Run("every start and byte is answered once, and a stop or a refusal is not", func(t *testing.T) {
		p := &protocolPart{}
		got, err := drive(t, p, "W w05 R r n p")
		if got != "0000002a" || err != nil {
			t.Errorf("answered %s, ended with %v", got, err)
		}
		if want := "start false write 5 start true read"; strings.Join(p.got, " ") != want {
			t.Errorf("the part saw %q, want %q", strings.Join(p.got, " "), want)
		}
	})
	t.Run("a refused repeated start still answers the bytes that follow it", func(t *testing.T) {
		p := &protocolPart{refuseRead: true}
		got, _ := drive(t, p, "W w00 R r w05 p")
		if got != "00"+"00"+"01"+"ff"+"01" {
			t.Errorf("answered %s", got)
		}
		if strings.Join(p.got, " ") != "start false write 0 start true" {
			t.Errorf("the part was handed %q after its refusal", strings.Join(p.got, " "))
		}
	})
	t.Run("a stop leaves nothing open", func(t *testing.T) {
		p := &protocolPart{}
		if got, _ := drive(t, p, "W p w05 r"); got != "0001ff" || strings.Join(p.got, " ") != "start false" {
			t.Errorf("answered %s, and the part was handed %q", got, strings.Join(p.got, " "))
		}
	})
	t.Run("a request of no known kind ends the connection unanswered", func(t *testing.T) {
		got, err := play(t, &protocolPart{}, []byte{'x', 0, 'W', 0})
		if got != "" || !errors.Is(err, ErrFrame) {
			t.Errorf("answered %q, ended with %v", got, err)
		}
	})
	t.Run("half a request is a connection cut off", func(t *testing.T) {
		got, err := play(t, &protocolPart{}, []byte{'W', 0, 'R'})
		if got != "\x00" || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("answered %q, ended with %v", got, err)
		}
	})
	t.Run("a write that cannot be sent ends the connection", func(t *testing.T) {
		err := serve(t, frames(t, "W"), failing{}, &protocolPart{})
		if !errors.Is(err, errBroken) {
			t.Errorf("ended with %v", err)
		}
	})
}

var errBroken = errors.New("broken")

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errBroken }

// play plays raw bytes to d and returns the answers.
func play(t testing.TB, d Device, in []byte) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := serve(t, in, &out, d)
	return out.String(), err
}

func FuzzServe(f *testing.F) {
	for _, p := range parts() {
		for _, s := range p.steps {
			f.Add(frames(f, s.script))
		}
	}
	for _, script := range []string{"W w00 R r r r r r r r r r r p", "W w06 w04 w31 w12 w30 p", "W w07 w31 w05 w27 p",
		"W w07 w30 w02 w27 p", "W w00 w85 p"} {
		f.Add(frames(f, script))
	}
	f.Add([]byte{'x', 0})
	f.Add([]byte{'W'})
	f.Fuzz(func(t *testing.T, in []byte) {
		image, _ := ramp()
		e, _ := NewEEPROM(256)
		e.Set(image)
		s := NewSensor()
		s.Set(21.5)
		chip, _ := NewRTC("nct3018y", func() time.Time { return chipStart }, func(time.Time) {})
		for _, d := range []Device{s, e, NewRegisters(), NewSensor(), chip} {
			out, err := play(t, d, in)
			want := 0
			for i := 0; i+1 < len(in); i += 2 {
				if bytes.IndexByte([]byte("WRwr"), in[i]) >= 0 {
					want++
				} else if bytes.IndexByte([]byte("np"), in[i]) < 0 {
					break
				}
			}
			if len(out) != want {
				t.Fatalf("%d answers to %d requests", len(out), want)
			}
			whole := len(in)%2 == 0
			for i := 0; i < len(in); i += 2 {
				whole = whole && bytes.IndexByte([]byte("WRwrnp"), in[i]) >= 0
			}
			if (err == nil) != whole {
				t.Fatalf("a connection of whole requests alone: %v, and it ended with %v", whole, err)
			}
		}
	})
}
