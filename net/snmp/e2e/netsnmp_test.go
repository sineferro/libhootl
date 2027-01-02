// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/net/snmp"
)

// failsafe ends what hangs. No test that passes waits for it.
const failsafe = time.Minute

func program(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(filepath.Join(os.Getenv("LIBHOOTL_SNMP"), name))
	if err != nil {
		why := "there is no " + name + " in LIBHOOTL_SNMP, or else in the PATH"
		if os.Getenv("LIBHOOTL_E2E") == "required" {
			t.Fatal(why)
		}
		t.Skip(why)
	}
	return path
}

// strip is a table of 40 outlets with a name in front of them. An outlet's state may be set to 1 or 2.
type strip struct {
	mu     sync.Mutex
	states [40]int32
}

var (
	base  = snmp.OID{1, 3, 6, 1, 4, 1, 32473, 1}
	name  = base.Append(1, 0)
	state = base.Append(2)
)

// snapshot is the rows of one instant.
type snapshot struct {
	strip *strip
	rows  []snmp.Binding
}

func (s *strip) view() snmp.View {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []snmp.Binding{{OID: name, Value: snmp.Text("strip one")}}
	for i, v := range s.states {
		rows = append(rows, snmp.Binding{OID: state.Append(uint32(i + 1)), Value: snmp.Integer(v)})
	}
	return snapshot{s, rows}
}

func (v snapshot) Get(o snmp.OID) snmp.Value {
	for _, row := range v.rows {
		if row.OID.Compare(o) == 0 {
			return row.Value
		}
	}
	return snmp.NoSuchObject
}

func (v snapshot) Next(after snmp.OID) (snmp.Binding, bool) {
	i := slices.IndexFunc(v.rows, func(row snmp.Binding) bool { return row.OID.Compare(after) > 0 })
	if i < 0 {
		return snmp.Binding{}, false
	}
	return v.rows[i], true
}

func (v snapshot) Check(bindings []snmp.Binding) (func() error, error) {
	set := map[int]int32{}
	for i, b := range bindings {
		n := len(state)
		if len(b.OID) != n+1 || b.OID[:n].Compare(state) != 0 || b.OID[n] < 1 || b.OID[n] > 40 {
			return nil, &snmp.SetError{Status: snmp.StatusNotWritable, Index: i}
		}
		if b.Value.Kind() != snmp.KindInteger {
			return nil, &snmp.SetError{Status: snmp.StatusWrongType, Index: i}
		}
		if b.Value.Int() != 1 && b.Value.Int() != 2 {
			return nil, &snmp.SetError{Status: snmp.StatusWrongValue, Index: i}
		}
		set[int(b.OID[n])-1] = b.Value.Int()
	}
	return func() error {
		v.strip.mu.Lock()
		defer v.strip.mu.Unlock()
		for i, n := range set {
			v.strip.states[i] = n
		}
		return nil
	}, nil
}

// serve serves a strip until the test ends, and returns its address.
func serve(t *testing.T) string {
	t.Helper()
	s := &strip{}
	for i := range s.states {
		s.states[i] = 1
	}
	a, err := snmp.New(snmp.Config{View: s.view,
		Communities: []snmp.Community{{Name: "reads"}, {Name: "writes", Write: true}}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan error, 1)
	go func() { over <- a.Serve(ctx, c) }()
	t.Cleanup(func() {
		cancel()
		if err := <-over; err != nil {
			t.Error(err)
		}
	})
	return c.LocalAddr().String()
}

// run runs a program of net-snmp as a client of version 2c, with no configuration and no MIB of this computer.
func run(t *testing.T, program, community, address string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), failsafe)
	t.Cleanup(cancel)
	// Names and values as numbers; no second try, which would hide a request that got no answer.
	all := []string{"-v2c", "-c", community, "-One", "-r", "0", "-t", strconv.Itoa(int(failsafe / time.Second))}
	options := 0
	for options < len(args) && strings.HasPrefix(args[options], "-") {
		options++
	}
	all = append(append(append(all, args[:options]...), address), args[options:]...)
	cmd := exec.CommandContext(ctx, program, all...)
	home := t.TempDir()
	cmd.Env = []string{"HOME=" + home, "SNMPCONFPATH=" + home, "SNMP_PERSISTENT_DIR=" + home, "MIBS=", "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// outlets is what a walk prints of the outlets, all in the state 1 but those given.
func outlets(other map[int]int) string {
	var b strings.Builder
	for i := 1; i <= 40; i++ {
		v, ok := other[i]
		if !ok {
			v = 1
		}
		b.WriteString("." + state.Append(uint32(i)).String() + " = INTEGER: " + strconv.Itoa(v) + "\n")
	}
	return b.String()
}

func TestGet(t *testing.T) {
	get := program(t, "snmpget")
	address := serve(t)
	out, err := run(t, get, "reads", address, "."+name.String(), "."+state.Append(41).String())
	want := "." + name.String() + ` = STRING: "strip one"` + "\n." + state.Append(41).String() +
		" = No Such Object available on this agent at this OID\n"
	if err != nil || out != want {
		t.Errorf("%v: %q, want %q", err, out, want)
	}
}

// The walks go over all rows and end: one request for each, or one for many.
func TestWalk(t *testing.T) {
	for _, walk := range [][]string{{"snmpwalk"}, {"snmpbulkwalk"}, {"snmpbulkwalk", "-Cr100"}} {
		t.Run(strings.Join(walk, " "), func(t *testing.T) {
			tool := program(t, walk[0])
			address := serve(t)
			out, err := run(t, tool, "reads", address, append(walk[1:], "."+base.String())...)
			want := "." + name.String() + ` = STRING: "strip one"` + "\n" + outlets(nil)
			// Where the walk comes to the end of all that there is, these programs may say so in a line of its own.
			out, _, _ = strings.Cut(out, "."+state.Append(40).String()+" = No more variables")
			if err != nil || out != want {
				t.Errorf("%v: %s", err, out)
			}
		})
	}
}

func TestSet(t *testing.T) {
	set, walk := program(t, "snmpset"), program(t, "snmpwalk")
	address := serve(t)
	column := "." + state.String()
	at := func(i uint32) string { return "." + state.Append(i).String() }
	wantStates := func(other map[int]int) {
		t.Helper()
		if out, err := run(t, walk, "reads", address, column); err != nil || !strings.HasPrefix(out, outlets(other)) {
			t.Errorf("%v: %s", err, out)
		}
	}
	for _, c := range []struct {
		name, community, why string
		bindings             []string
	}{
		{"a third binding that is wrong", "writes", "wrongValue", []string{at(1), "i", "2", at(2), "i", "2", at(3), "i", "3"}},
		{"a community that reads", "reads", "noAccess", []string{at(1), "i", "2"}},
		{"what cannot be written", "writes", "notWritable", []string{"." + name.String(), "s", "two"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, err := run(t, set, c.community, address, c.bindings...)
			if err == nil || !strings.Contains(out, "Reason: "+c.why) {
				t.Errorf("%v: %s, want %s", err, out, c.why)
			}
			wantStates(nil)
		})
	}
	out, err := run(t, set, "writes", address, at(1), "i", "2", at(40), "i", "2")
	if want := at(1) + " = INTEGER: 2\n" + at(40) + " = INTEGER: 2\n"; err != nil || out != want {
		t.Errorf("%v: %q, want %q", err, out, want)
	}
	wantStates(map[int]int{1: 2, 40: 2})
}
