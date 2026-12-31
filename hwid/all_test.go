// SPDX-License-Identifier: BSD-3-Clause

package hwid_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/hwid"
)

const (
	sampleUUID = "3f2a9c1e-7b4d-4e6f-9a10-2b3c4d5e6f70"
	sampleMAC  = "0e:11:22:33:44:55"
	sampleWWN  = "5000c500a1b2c3d4"
)

var dashedMAC = strings.ReplaceAll(sampleMAC, ":", "-")

// placeCases are texts with one number, and with none where found is empty.
var placeCases = []struct {
	text, found, name string
	sure              bool
}{
	{sampleMAC, sampleMAC, "", true}, {"0E11.2233.4455", "0E11.2233.4455", "", true}, {"0E1122334455", "0E1122334455", "", true},
	{"0e:11-22:33-44:55", "0e:11-22:33-44:55", "", true},
	{"NIC1-" + sampleMAC, sampleMAC, "", true}, {sampleMAC + "-eth0", sampleMAC, "", true},
	{"vlan10-" + sampleMAC, sampleMAC, "", true}, {"eth0:" + sampleMAC, sampleMAC, "", true},
	{"Port:1:" + sampleMAC, sampleMAC, "", true}, {"eth0-" + dashedMAC, dashedMAC, "", true},
	{dashedMAC + "-eth0", dashedMAC, "", true},
	{"up enx0e1122334455 now", "0e1122334455", "enx", true}, {"up enx001122334455 now", "001122334455", "enx", true},
	{"/home/rvuser/0e1122334455.log", "0e1122334455", "", true}, {"at 001122334455 now", "001122334455", "", false},
	{"at deadbeefcafe now", "deadbeefcafe", "", false}, {"MAC address[1]: deadbeefcafe-1", "deadbeefcafe", "", true},
	{"00:00:00:00:00:00", "00:00:00:00:00:00", "", true},

	{"urn:uuid:" + sampleUUID, sampleUUID, "", true}, {"GPU-" + sampleUUID, sampleUUID, "", true},
	{sampleUUID + "-0", sampleUUID, "", true},
	{"nqn.2014-08.org.nvmexpress:uuid:" + sampleUUID, sampleUUID, "", true},
	{"/exports/a_" + strings.ReplaceAll(sampleUUID, "-", "_") + "/b_c", strings.ReplaceAll(sampleUUID, "-", "_"), "", true},
	{strings.ReplaceAll(sampleUUID, "-", ""), strings.ReplaceAll(sampleUUID, "-", ""), "", true},

	{"naa." + sampleWWN, sampleWWN, "naa.", true}, {"id EUI." + sampleWWN, sampleWWN, "EUI.", true},
	{"wwn-0x" + sampleWWN + "-part1", sampleWWN, "wwn-0x", true},
	{"port 506b:4b03:00a1:b2c5 up", "506b:4b03:00a1:b2c5", "", true},
	{"GUID:506b:4b03:00a1:b2c5", "506b:4b03:00a1:b2c5", "", true},
	{"port[1]:506b:4b03:00a1:b2c5: up", "506b:4b03:00a1:b2c5", "", true},
	{"506b:4b03:00a1:b2c5:Port1", "506b:4b03:00a1:b2c5", "", true}, {"1000:5e03:0000:2002", "1000:5e03:0000:2002", "", true},
	{"1000:5eff:fe00:2002", "1000:5eff:fe00:2002", "", true}, {"50:6b:4b:03:00:a1:b2:c5", "50:6b:4b:03:00:a1:b2:c5", "", true},
	{"10de:2330:10de:16c1", "10de:2330:10de:16c1", "", false}, {"1000:5e04:0000:2002", "1000:5e04:0000:2002", "", false},
	{"at " + sampleWWN, sampleWWN, "", false}, {"at 0x" + sampleWWN + ".", "0x" + sampleWWN, "", false},
	{"at 0X506B:4B03:00A1:B2C5", "0X506B:4B03:00A1:B2C5", "", false}, {"506b-4b03-00a1-b2c5", "506b-4b03-00a1-b2c5", "", false},
	{"0x50-6b-4b-03-00-a1-b2-c5", "0x50-6b-4b-03-00-a1-b2-c5", "", false},

	{"0123-" + dashedMAC, "", "", false}, {dashedMAC + "-0123", "", "", false}, {sampleMAC + "0", "", "", false},
	{"fe80::" + sampleMAC + ":1", "", "", false}, {"fd00:1:" + sampleMAC, "", "", false}, {sampleMAC + ":66", "", "", false},
	{"x" + sampleUUID, "", "", false}, {"fenx0e1122334455", "", "", false}, {"0x0e1122334455", "", "", false},
	{"naa." + sampleWWN + "e", "", "", false}, {"506b:4b03:00a1:b2c5:1", "", "", false}, {"1:506b:4b03:00a1:b2c5", "", "", false},
	{"506b:4b03:00a1:b2c5::", "", "", false}, {":506b:4b03:00a1:b2c5", "", "", false},
	{"506b-4b03-00a1-b2c5-0001", "", "", false},
	{"0x506b4b0300a1b2c5e", "", "", false}, {"x0x506b4b0300a1b2c5", "", "", false}, {"0e:11:22:33:44", "", "", false},
	{"", "", "", false},
	{"SN RVB2K9Q7741, 2026-12-08T13:00:52Z, 10.77.3.11", "", "", false},
}

func TestAll(t *testing.T) {
	for _, c := range placeCases {
		var want []hwid.Place
		if c.found != "" {
			at := strings.Index(c.text, c.found)
			digits := hwid.Digits(hwid.Hex(strings.TrimPrefix(strings.ToLower(c.found), "0x")))
			want = []hwid.Place{{at, at + len(c.found), digits, c.name, c.sure}}
		}
		if got := hwid.All(c.text); !slices.Equal(got, want) {
			t.Errorf("%q: %+v, want %+v", c.text, got, want)
		}
	}
}

// Several numbers of one line are found, in order, and the digits lead from one notation to the other.
func TestAllOfALine(t *testing.T) {
	line := "link " + sampleMAC + " (" + dashedMAC + "), guid 0x0e11220300334455, unit " + sampleUUID
	got := hwid.All(line)
	if len(got) != 4 || got[0].Digits != got[1].Digits || got[2].Digits.MAC() != got[0].Digits ||
		line[got[3].Start:] != sampleUUID {
		t.Errorf("found %+v", got)
	}
}

func TestEndsAddress(t *testing.T) {
	for before, want := range map[string]bool{"": false, "to": false, ":": true, "::": true, "fd00:1:": true,
		"a:1:": true, "1:1:": true,
		"eth0:": false, "Port:1:": false, "ab12:": false, "2:": false, "NIC1:": false, "fd00::1:": true} {
		if got := hwid.EndsAddress(before+sampleMAC, len(before)); got != want {
			t.Errorf("after %q: %v, want %v", before, got, want)
		}
	}
}

// Every place is a number that lies within the text, in order, and one that stands apart is always found.
func FuzzAll(f *testing.F) {
	for _, c := range placeCases {
		f.Add(c.text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		got := hwid.All(text + " " + sampleMAC)
		last := -1
		for _, p := range got {
			if n := len(p.Digits); p.Start < last || p.End > len(text)+1+len(sampleMAC) || n != 12 && n != 16 && n != 32 {
				t.Fatalf("%q: %+v after %d", text, p, last)
			}
			if p.Digits.WriteAs((text + " " + sampleMAC)[p.Start:p.End]) == "" {
				t.Fatalf("%q: %+v cannot be written again", text, p)
			}
			last = p.Start
		}
		if len(got) == 0 || got[len(got)-1].Start != len(text)+1 {
			t.Fatalf("%q: the address behind it is not found", text)
		}
	})
}
