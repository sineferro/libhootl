// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	maxFile   = 64 << 20
	maxFuses  = 1 << 28
	maxDigits = 9 // of a number
)

// file is what a JEDEC file says, by the standard JESD3.
type file struct {
	Design       string   `json:"design"` // the text before the first field
	Notes        []string `json:"notes"`
	Fuses        int      `json:"fuses"`
	Default      *int     `json:"default,omitempty"` // the state of the fuses that are not listed
	Areas        []area   `json:"areas"`
	Fields       []field  `json:"fields"` // all others, as they stand
	Vectors      int      `json:"vectors"`
	FuseSum      checksum `json:"fuseChecksum"`
	Transmission checksum `json:"transmissionChecksum"`
	Damage       []string `json:"damage,omitempty"`

	bits   []byte // the fuses, the first in the lowest bit
	listed []byte // which of them are listed, in the same way
}

// area is fuses that follow one another, in the rows that the file has them in.
type area struct {
	At    int `json:"at"`
	Fuses int `json:"fuses"`
	Rows  int `json:"rows"`
	Width int `json:"width"` // the fuses in a row, or 0 if the rows differ
}

type field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// checksum is one that the file states, and one that its data has.
type checksum struct {
	Stated string `json:"stated,omitempty"`
	Is     string `json:"is"`
	Right  *bool  `json:"right,omitempty"` // not there if none is stated
}

func (c *checksum) compare() {
	if c.Stated != "" {
		c.Right = new(strings.EqualFold(c.Stated, c.Is))
	}
}

func (c *checksum) wrong() bool { return c.Right != nil && !*c.Right }

const (
	stx = 2
	etx = 3
)

func parse(b []byte) (*file, error) {
	begin := bytes.IndexByte(b, stx)
	if begin < 0 {
		return nil, errors.New("it is no JEDEC file: there is no STX, the character with which its data begins")
	}
	b = b[begin:]
	f := &file{Notes: []string{}, Areas: []area{}, Fields: []field{}}
	body, behind, whole := bytes.Cut(b, []byte{etx})
	if whole {
		sum := uint16(0)
		for _, c := range b[:len(body)+1] {
			sum += uint16(c & 0x7f) // the parity does not count
		}
		f.Transmission.Is = fmt.Sprintf("%04X", sum)
		switch {
		case len(bytes.Trim(behind, " \t\r\n\x00\x1a")) == 0: // some systems end a text with 0x1a, or fill it up
		case len(behind) < 4 || !isHex(behind[:4]):
			f.damaged("its transmission checksum has not four hexadecimal digits")
		case string(behind[:4]) != "0000": // which the standard has for programs that cannot tell what is sent in the end
			f.Transmission.Stated = string(behind[:4])
		}
		f.Transmission.compare()
	} else {
		f.damaged("it has no end, which is the character ETX")
	}
	design, rest, _ := bytes.Cut(body[1:], []byte("*"))
	f.Design = tidy(design)
	for len(rest) > 0 {
		var one []byte
		one, rest, whole = bytes.Cut(rest, []byte("*"))
		if one = bytes.TrimSpace(one); len(one) == 0 {
			continue
		}
		if !whole {
			f.damaged("its last field has no end")
		}
		f.field(one[0], one[1:])
	}
	if f.Fuses > 0 {
		f.finish()
	} else if len(f.Damage) == 0 {
		f.damaged("it does not say how many fuses there are")
	}
	return f, nil
}

func (f *file) damaged(format string, args ...any) {
	switch s := fmt.Sprintf(format, args...); len(f.Damage) {
	default:
		f.Damage = append(f.Damage, s)
	case 16: // the first tell enough
		f.Damage = append(f.Damage, "there is more damage")
	case 17:
	}
}

func isHex(b []byte) bool {
	return len(bytes.Trim(b, "0123456789abcdefABCDEF")) == 0
}

// tidy returns a text of several lines without what is only there for its form.
func tidy(b []byte) string {
	return strings.Join(strings.Fields(string(b)), " ")
}

func number(b []byte) (int, bool) {
	if len(b) == 0 || len(b) > maxDigits || len(bytes.Trim(b, "0123456789")) > 0 {
		return 0, false
	}
	n, err := strconv.Atoi(string(b))
	return n, err == nil
}

func (f *file) field(name byte, value []byte) {
	switch name {
	case 'N':
		// Many programs write the word.
		f.Notes = append(f.Notes, tidy(bytes.TrimPrefix(value, []byte("OTE"))))
	case 'L':
		f.list(value)
	case 'V':
		f.Vectors++
	case 'C':
		if value = bytes.TrimSpace(value); len(value) == 4 && isHex(value) {
			f.FuseSum.Stated = string(value) // the last one counts
		} else {
			f.damaged("the checksum of its fuses has not four hexadecimal digits")
		}
	case 'F':
		if s := string(bytes.TrimSpace(value)); s == "0" || s == "1" {
			f.Default = new(int(s[0] - '0'))
		} else {
			f.damaged("the default of its fuses is neither 0 nor 1")
		}
	case 'Q':
		if len(value) > 0 && value[0] == 'F' {
			n, ok := number(bytes.TrimSpace(value[1:]))
			switch {
			case !ok || n == 0 || n > maxFuses:
				f.damaged("the number of its fuses is not from 1 to %d", maxFuses)
			case f.Fuses > 0:
				f.damaged("it says twice how many fuses there are")
			default:
				f.Fuses, f.bits, f.listed = n, make([]byte, (n+7)/8), make([]byte, (n+7)/8)
			}
			return
		}
		fallthrough
	default:
		text := string(name) + tidy(value)
		n := 1
		if name == 'Q' && len(text) > 1 {
			n = 2
		}
		f.Fields = append(f.Fields, field{text[:n], strings.TrimSpace(text[n:])})
	}
}

// list reads the states of fuses, each row of them on a line.
func (f *file) list(b []byte) {
	if f.Fuses == 0 {
		f.damaged("it does not say how many fuses there are before it lists them")
		return
	}
	n := bytes.IndexAny(b, " \t\r\n")
	if n < 0 {
		n = len(b)
	}
	at, ok := number(b[:n])
	if !ok {
		f.damaged("a list of fuses does not begin with a number")
		return
	}
	a := area{At: at}
	for row := range bytes.Lines(b[n:]) {
		width := 0
		for _, c := range row {
			switch c {
			case '0', '1':
				if i := at + a.Fuses; i < f.Fuses {
					bit := byte(1) << (i % 8)
					f.listed[i/8] |= bit
					f.bits[i/8] &^= bit
					f.bits[i/8] |= (c - '0') << (i % 8)
				}
				a.Fuses++
				width++
			case ' ', '\t', '\r', '\n':
			default:
				f.damaged("the list of fuses at %d has something else than 0 and 1", at)
				return
			}
		}
		if width == 0 {
			continue
		}
		if a.Rows == 0 {
			a.Width = width
		} else if a.Width != width {
			a.Width = 0
		}
		a.Rows++
	}
	if at+a.Fuses > f.Fuses {
		f.damaged("the list of fuses at %d goes past the last fuse", at)
	}
	f.join(a)
}

// join adds an area. Many files have a list for each row.
func (f *file) join(a area) {
	if n := len(f.Areas); n > 0 {
		if before := &f.Areas[n-1]; before.At+before.Fuses == a.At {
			before.Fuses += a.Fuses
			before.Rows += a.Rows
			if before.Width != a.Width {
				before.Width = 0
			}
			return
		}
	}
	f.Areas = append(f.Areas, a)
}

// finish gives the fuses that are not listed their default, and adds all up.
func (f *file) finish() {
	missing := 0
	for i := range f.Fuses {
		if f.listed[i/8]>>(i%8)&1 == 0 {
			missing++
			if f.Default != nil {
				f.bits[i/8] |= byte(*f.Default&1) << (i % 8)
			}
		}
	}
	if missing > 0 && f.Default == nil {
		f.damaged("%d fuses are not listed, and there is no default for them", missing)
	}
	sum := uint16(0)
	for _, b := range f.bits {
		sum += uint16(b)
	}
	f.FuseSum.Is = fmt.Sprintf("%04X", sum)
	f.FuseSum.compare()
}
