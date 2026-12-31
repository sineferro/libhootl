// SPDX-License-Identifier: BSD-3-Clause

package pci_test

import (
	"encoding"
	"errors"
	"fmt"
	"testing"

	"github.com/sineferro/libhootl/pcie/pci"
)

func TestSpeedOf(t *testing.T) {
	for generation, want := range map[int]pci.Speed{-1: "", 0: "", 1: "2.5GT/s", 3: "8GT/s", 7: "128GT/s", 8: ""} {
		if got := pci.SpeedOf(generation); got != want {
			t.Errorf("generation %d has %q, want %q", generation, got, want)
		}
		if got := want.Generation(); want != "" && got != generation {
			t.Errorf("%s is of generation %d, want %d", want, got, generation)
		}
	}
	for _, none := range []pci.Speed{"", "10GT/s", "8.0GT/s"} {
		if got := none.Generation(); got != 0 {
			t.Errorf("%q is of generation %d", none, got)
		}
	}
}

// A text that is read is written as it was, and any other is refused with ErrText.
func FuzzText(f *testing.F) {
	for _, s := range []string{"0000:01:00.0", "10000:e1:1f.7", "010000:e1:1f.7", "0000:e1:20.0", "0000:00", "010000:e0",
		"1234:51cd", "1234:51cdf", "060400", "0604", "02", "2", "2.5GT/s", "8.0GT/s", "none", "1023", "1024", "00", "-1", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		for _, v := range []encoding.TextUnmarshaler{new(pci.Address), new(pci.Bus), new(pci.ID), new(pci.Class), new(pci.Byte),
			new(pci.Speed), new(pci.Node)} {
			if err := v.UnmarshalText([]byte(text)); err != nil {
				if !errors.Is(err, pci.ErrText) {
					t.Fatalf("%T of %q: %v", v, text, err)
				}
				continue
			}
			var again string
			switch v := v.(type) {
			case *pci.Speed:
				again = string(*v)
			case *pci.Node:
				n, _ := v.MarshalYAML()
				again = fmt.Sprint(n)
			default:
				again = fmt.Sprint(v)
			}
			if again != text {
				t.Fatalf("%T of %q is written as %q", v, text, again)
			}
		}
	})
}
