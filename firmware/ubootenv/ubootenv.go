// SPDX-License-Identifier: BSD-3-Clause

// Package ubootenv reads and writes the boot environment that U-Boot keeps in a flash region: four bytes of CRC-32 (IEEE,
// little endian) of the rest, then each variable as name=value and a zero byte, an empty entry to end them, and zero
// padding to the region's size. Errors are fixed words; none quotes the bytes.
//
// Read and Write are for that form. Form has the others: one with the CRC in big endian, and one that is kept twice.
package ubootenv

import (
	"bytes"
	"errors"
	"slices"
	"strings"
)

var (
	// ErrFull is the refusal to write variables that do not fit the region.
	ErrFull = errors.New("ubootenv: variables do not fit")
	// ErrVar is the refusal to write a variable that would read as another: a name with an equals sign, or a zero byte.
	ErrVar = errors.New("ubootenv: a variable cannot be written")
)

const crcSize = 4

// Var is one variable.
type Var struct{ Name, Value string }

// Vars are variables in the order they were kept, each name once.
type Vars []Var

// Size returns the bytes that v takes in a region, with the CRC and the empty entry. Write needs a region of that size at least.
func (v Vars) Size() int {
	n := crcSize + 1
	for _, e := range v {
		n += len(e.Name) + len("=") + len(e.Value) + 1
	}
	return n
}

// Read returns the variables in b, which is ok only where the CRC holds and the entries end in an empty one. An entry without
// an equals sign is skipped, and a later entry of a name replaces the value of the first, which keeps its place.
func Read(b []byte) (Vars, bool) { return Form{}.Read(b) }

// entries reads variables to the empty entry that ends them. One without a name and an equals sign is skipped, or refuses the
// whole where strict.
func entries(rest []byte, strict bool) (Vars, bool) {
	var out Vars
	at := map[string]int{} // the place of each name in out
	for {
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			return nil, false
		}
		if end == 0 {
			return out, true
		}
		name, value, ok := strings.Cut(string(rest[:end]), "=")
		switch {
		case strict && (!ok || name == ""):
			return nil, false
		case ok:
			if i, seen := at[name]; seen {
				out[i].Value = value
			} else {
				at[name] = len(out)
				out = append(out, Var{name, value})
			}
		}
		rest = rest[end+1:]
	}
}

// List returns the variables of a list as a boot loader holds its built-in ones: each name=value and a zero byte, an empty
// entry to end them, with no CRC. It is ok only where the list ends within b, holds a variable and every entry names one.
func List(b []byte) (Vars, bool) {
	out, ok := entries(b, true)
	return out, ok && len(out) > 0
}

// set puts v in its place in vs, which it may append to.
func set(vs Vars, v Var) Vars {
	if i := slices.IndexFunc(vs, func(o Var) bool { return o.Name == v.Name }); i >= 0 {
		vs[i].Value = v.Value
		return vs
	}
	return append(vs, v)
}

// Write returns exactly size bytes holding v, ErrFull where it does not fit, or ErrVar.
func Write(v Vars, size int) ([]byte, error) { return Form{}.Write(v, size) }

// Merge returns have with each of want put in its place: a value replaced where its name is, else appended in want's order.
// It does not change have.
func Merge(have Vars, want []Var) Vars {
	out := slices.Clone(have)
	for _, w := range want {
		out = set(out, w)
	}
	return out
}
