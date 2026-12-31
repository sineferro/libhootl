// SPDX-License-Identifier: BSD-3-Clause

package pldm

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/mctp"
	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/message"
)

// wantParams are the bytes of GetFirmwareParameters for the device's one component.
func wantParams(t *testing.T, active, pending string, methods uint16) []byte {
	t.Helper()
	p := message.Parameters{ActiveSet: message.ASCII(active), PendingSet: message.ASCII(pending), Component: message.Component{
		Classification: message.ClassFirmware, Identifier: 1, Active: message.ASCII(active), Pending: message.ASCII(pending),
		ActivationMethods: methods}}
	b, err := p.Data()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// applied takes the device from the state APPLY to READY.
func (u *updater) applied() {
	u.t.Helper()
	u.part.state.Applying = false
	u.part.state.Pending = "2.0"
	u.d.changed(u.now)
	s := u.one(u.sort(u.got()), message.CmdApplyComplete)
	u.respond(s, message.Success, nil)
}

func TestInventory(t *testing.T) {
	u := newUpdater(t)
	ids := u.update(message.CmdQueryDeviceIdentifiers, nil)
	want := append([]byte{28, 0, 0, 0, 2, 1, 0, 4, 0, 0xd9, 0x7e, 0, 0, 2, 0, 16, 0}, uuidBytes[:]...)
	if ids.code != 0 || !bytes.Equal(ids.data, want) {
		t.Errorf("identifiers = %#x %x, want %x", ids.code, ids.data, want)
	}
	params := func(what string, active, pending string, methods uint16) {
		t.Helper()
		r := u.update(message.CmdGetFirmwareParameters, nil)
		if r.code != 0 || !bytes.Equal(r.data, wantParams(t, active, pending, methods)) {
			t.Errorf("%s: parameters = %#x %x", what, r.code, r.data)
		}
	}
	params("an active version", "1.0", "", 4)
	u.part.state.Pending = "2.0"
	params("a pending one not yet activated", "1.0", "", 4)
	u.to(5, 100)
	u.applied()
	if r := u.update(message.CmdActivateFirmware, []byte{0}); r.code != 0 || !bytes.Equal(r.data, []byte{0, 0}) {
		t.Fatalf("activate = %+v", r)
	}
	params("after activation", "1.0", "2.0", 4)
	for _, m := range []uint16{1 << 0, 1 << 2, 1 << 3, 1 << 4, 1 << 5} {
		u.part.state.Methods = m
		params("the rule's method", "1.0", "2.0", m)
	}
	u.part.state = State{Active: "2.0", Methods: 4}
	params("after the part's reset", "2.0", "", 4)
	u.part.state.Active = ""
	if r := u.update(message.CmdGetFirmwareParameters, nil); r.code != 1 {
		t.Errorf("with no active version: %#x", r.code)
	}
}

func TestStateMachine(t *testing.T) {
	const (
		ru  = message.CmdRequestUpdate
		pc  = message.CmdPassComponentTable
		uc  = message.CmdUpdateComponent
		act = message.CmdActivateFirmware
		cc  = message.CmdCancelUpdateComponent
		cu  = message.CmdCancelUpdate
	)
	data := map[uint8][]byte{
		ru: requestUpdate(64, 1, "set"), pc: passTable(5, message.ClassFirmware, 1), uc: updateComponent(1, 100, str("2.0")),
		act: {0}, cc: nil, cu: nil, message.CmdQueryDeviceIdentifiers: nil, message.CmdGetFirmwareParameters: nil,
		message.CmdGetStatus: nil, 0x11: nil,
	}
	type step struct {
		code, next uint8
	}
	// the codes and next states, by state: IDLE, LEARN, READY, DOWNLOAD, VERIFY, APPLY
	const (
		ok, out, in, already = 0, message.NotInUpdateMode, message.InvalidState, message.AlreadyInUpdateMode
		incomplete           = message.IncompleteUpdate
	)
	table := map[uint8][6]step{
		ru:  {{ok, 1}, {already, 1}, {already, 2}, {already, 3}, {already, 4}, {already, 5}},
		pc:  {{out, 0}, {ok, 2}, {in, 2}, {in, 3}, {in, 4}, {in, 5}},
		uc:  {{out, 0}, {in, 1}, {ok, 3}, {in, 3}, {in, 4}, {in, 5}},
		act: {{out, 0}, {in, 1}, {incomplete, 2}, {in, 3}, {in, 4}, {in, 5}},
		cc:  {{out, 0}, {in, 1}, {in, 2}, {ok, 2}, {ok, 2}, {ok, 2}},
		cu:  {{out, 0}, {ok, 0}, {ok, 0}, {ok, 0}, {ok, 0}, {ok, 0}},

		message.CmdQueryDeviceIdentifiers:                    {{ok, 0}, {ok, 1}, {ok, 2}, {ok, 3}, {ok, 4}, {ok, 5}},
		message.CmdGetFirmwareParameters:                     {{ok, 0}, {ok, 1}, {ok, 2}, {ok, 3}, {ok, 4}, {ok, 5}},
		message.CmdGetStatus:                                 {{ok, 0}, {ok, 1}, {ok, 2}, {ok, 3}, {ok, 4}, {ok, 5}},
		0x11 /* GetPackageData, which the device has not */ : {{5, 0}, {5, 1}, {5, 2}, {5, 3}, {5, 4}, {5, 5}},
	}
	for cmd, row := range table {
		for state, want := range row {
			t.Run(fmt.Sprintf("command %#x in state %d", cmd, state), func(t *testing.T) {
				u := newUpdater(t)
				u.to(uint8(state), 100)
				r := u.update(cmd, data[cmd])
				cur, _, _ := u.status()
				if r.absent || r.code != want.code || cur != want.next {
					t.Errorf("code %#x and state %d, want %#x and %d", r.code, cur, want.code, want.next)
				}
			})
		}
	}
	t.Run("activation when the component is applied goes to IDLE with its reason", func(t *testing.T) {
		u := newUpdater(t)
		u.to(5, 100)
		u.applied()
		if r := u.update(act, []byte{1}); r.code != message.SelfContainedNotPermitted {
			t.Errorf("self contained: %#x", r.code)
		}
		r := u.update(act, []byte{0})
		cur, prev, reason := u.status()
		if r.code != 0 || cur != 0 || prev != 6 || reason != 1 || len(u.part.flashed) != 1 {
			t.Errorf("%#x, state %d from %d for %d", r.code, cur, prev, reason)
		}
	})
	t.Run("a new update has nothing applied yet", func(t *testing.T) {
		u := newUpdater(t)
		u.to(5, 100)
		u.applied()
		u.update(cu, nil)
		u.to(2, 0)
		if r := u.update(act, []byte{0}); r.code != message.IncompleteUpdate {
			t.Errorf("%#x", r.code)
		}
	})
	t.Run("the transfer flags of the table", func(t *testing.T) {
		u := newUpdater(t)
		u.to(1, 0)
		for _, flag := range []uint8{1, 2} {
			u.update(pc, passTable(flag, message.ClassFirmware, 1))
			if cur, _, _ := u.status(); cur != 1 {
				t.Errorf("flag %d: state %d", flag, cur)
			}
		}
		if r := u.update(pc, passTable(3, message.ClassFirmware, 1)); r.code != message.InvalidData {
			t.Errorf("a bad flag: %#x", r.code)
		}
		u.update(pc, passTable(4, message.ClassFirmware, 1))
		if cur, _, _ := u.status(); cur != 2 {
			t.Errorf("the last: state %d", cur)
		}
	})
	for state := uint8(1); state <= 5; state++ {
		t.Run(fmt.Sprintf("120 s without the agent in state %d ends in IDLE", state), func(t *testing.T) {
			u := newUpdater(t)
			u.to(state, 100)
			if state == 5 {
				u.part.state.Applying = false
				u.part.state.Pending = "2.0"
				u.d.changed(u.now)
				u.got()
			}
			u.pass(119 * time.Second)
			if cur, _, _ := u.status(); cur != state {
				t.Fatalf("after 119 s: state %d", cur)
			}
			u.pass(120 * time.Second)
			cur, prev, reason := u.status()
			if cur != 0 || prev != state || reason != state+2 {
				t.Errorf("state %d from %d for %d", cur, prev, reason)
			}
		})
	}
}

func TestPowerLostAtFlash(t *testing.T) {
	t.Run("a flash that the power's loss comes before writes nothing and tells nothing", func(t *testing.T) {
		u := newUpdater(t)
		s := u.to(4, 100)
		u.part.before = u.d.PowerLost
		r := u.respond(s, message.Success, nil)
		if len(u.part.flashed) != 0 || len(r.then) != 0 {
			t.Errorf("flashed %q, sent %+v", u.part.flashed, r.then)
		}
	})
}

func TestDownload(t *testing.T) {
	img := image(3000)
	t.Run("in order, the last chunk padded, and the count is the image's", func(t *testing.T) {
		u := newUpdater(t)
		first := u.to(3, len(img))
		var asked [][2]int
		s := first
		for s.h.Command == message.CmdRequestFirmwareData {
			at, n := span(s)
			asked = append(asked, [2]int{at, n})
			s = u.one(u.respond(s, 0, chunk(s, img)), u.nextOf(at+n, len(img)))
		}
		want := [][2]int{{0, 1024}, {1024, 1024}, {2048, 952}}
		if fmt.Sprint(asked) != fmt.Sprint(want) {
			t.Errorf("asked %v", asked)
		}
		if u.d.offset != 3000 {
			t.Errorf("counted %d", u.d.offset)
		}
	})
	t.Run("a tail under the baseline is asked at the baseline and counted to the size only", func(t *testing.T) {
		u := newUpdater(t)
		s := u.to(3, 1030)
		s = u.one(u.respond(s, 0, chunk(s, img[:1030])), message.CmdRequestFirmwareData)
		if at, n := span(s); at != 1024 || n != 32 {
			t.Fatalf("asked %d at %d", n, at)
		}
		u.one(u.respond(s, 0, chunk(s, img[:1030])), message.CmdTransferComplete)
		if u.d.offset != 1030 {
			t.Errorf("counted %d", u.d.offset)
		}
	})
	t.Run("the agent's own size of transfer is the most asked", func(t *testing.T) {
		u := newUpdater(t)
		u.update(message.CmdRequestUpdate, requestUpdate(64, 1, "s"))
		u.update(message.CmdPassComponentTable, passTable(5, message.ClassFirmware, 1))
		r := u.update(message.CmdUpdateComponent, updateComponent(1, 100, str("2.0")))
		if _, n := span(u.one(r, message.CmdRequestFirmwareData)); n != 64 {
			t.Errorf("asked %d", n)
		}
	})
	for _, row := range []struct {
		name string
		code uint8
		data []byte
	}{{"a wrong length", 0, []byte{1, 2, 3}}, {"an error", 1, nil}} {
		t.Run(row.name+" is asked again three times, then the transfer is given up", func(t *testing.T) {
			u := newUpdater(t)
			s := u.to(3, len(img))
			for i := range 3 {
				n := u.one(u.respond(s, row.code, row.data), message.CmdRequestFirmwareData)
				if at, _ := span(n); at != 0 || n.h.Instance == s.h.Instance {
					t.Fatalf("retry %d asks at %d with instance %d", i, at, n.h.Instance)
				}
				s = n
			}
			last := u.one(u.respond(s, row.code, row.data), message.CmdTransferComplete)
			if !bytes.Equal(last.data, []byte{0x0a}) {
				t.Errorf("ends with %x", last.data)
			}
			u.respond(last, 0, nil)
			if cur, _, _ := u.status(); cur != 3 {
				t.Errorf("state %d", cur)
			}
		})
	}
	t.Run("0x89 waits a second and asks again", func(t *testing.T) {
		u := newUpdater(t)
		s := u.to(3, len(img))
		if r := u.respond(s, message.RetryData, nil); r.then != nil {
			t.Fatalf("asked at once: %+v", r.then)
		}
		if r := u.pass(999 * time.Millisecond); r.then != nil {
			t.Fatalf("asked before FD_T2: %+v", r.then)
		}
		u.one(u.pass(time.Millisecond), message.CmdRequestFirmwareData)
	})
	t.Run("0x87 stops asking until the cancel", func(t *testing.T) {
		u := newUpdater(t)
		s := u.to(3, len(img))
		u.respond(s, message.CancelPending, nil)
		if r := u.pass(10 * time.Second); r.then != nil {
			t.Errorf("asked: %+v", r.then)
		}
		u.update(message.CmdCancelUpdateComponent, nil)
		if cur, _, _ := u.status(); cur != 2 {
			t.Errorf("state %d", cur)
		}
	})
	t.Run("no answer is asked twice more with the same instance, then given up", func(t *testing.T) {
		u := newUpdater(t)
		s := u.to(3, len(img))
		if r := u.pass(1999 * time.Millisecond); r.then != nil {
			t.Fatalf("asked before 2 s: %+v", r.then)
		}
		for range 2 {
			n := u.one(u.pass(2*time.Second), message.CmdRequestFirmwareData)
			if n.h.Instance != s.h.Instance || !bytes.Equal(n.data, s.data) {
				t.Fatalf("resent as %+v", n)
			}
		}
		last := u.one(u.pass(2*time.Second), message.CmdTransferComplete)
		if !bytes.Equal(last.data, []byte{0x0a}) {
			t.Errorf("ends with %x", last.data)
		}
	})
	t.Run("an answer to another instance is not taken", func(t *testing.T) {
		u := newUpdater(t)
		s := u.to(3, len(img))
		wrong := s
		wrong.h.Instance++
		if r := u.respond(wrong, 0, chunk(s, img)); r.then != nil {
			t.Errorf("taken: %+v", r.then)
		}
		wrong = s
		wrong.tag++
		if r := u.respond(wrong, 0, chunk(s, img)); r.then != nil {
			t.Errorf("taken by another tag: %+v", r.then)
		}
		u.dropped(errUnasked, 2)
	})
}

func (u *updater) nextOf(end, size int) uint8 {
	if end >= size {
		return message.CmdTransferComplete
	}
	return message.CmdRequestFirmwareData
}

func TestRefusals(t *testing.T) {
	for _, row := range []struct {
		name    string
		data    []byte
		refused bool
		code    uint8
	}{
		{"over the cap", updateComponent(1, maxImage+1, str("2.0")), false, 6},
		{"an image of nothing", updateComponent(1, 0, str("2.0")), false, 6},
		{"a version not printable", updateComponent(1, 100, str("2\x01")), false, 3},
		{"a version too long", updateComponent(1, 100, str(string(bytes.Repeat([]byte{'v'}, 65)))), false, 3},
		{"a version the firmware steps refuse", updateComponent(1, 100, str("2.0")), true, 5},
		{"another component", updateComponent(2, 100, str("2.0")), false, 6},
	} {
		t.Run(row.name, func(t *testing.T) {
			u := newUpdater(t)
			u.part.refuse = row.refused
			u.to(2, 0)
			r := u.update(message.CmdUpdateComponent, row.data)
			cur, _, _ := u.status()
			if r.code != 0 || r.data[0] != 1 || r.data[1] != row.code || r.then != nil || cur != 2 {
				t.Errorf("%#x %x, state %d, %+v", r.code, r.data, cur, r.then)
			}
		})
	}
	t.Run("the cap itself and the same version are taken", func(t *testing.T) {
		u := newUpdater(t)
		u.to(2, 0)
		if r := u.update(message.CmdUpdateComponent, updateComponent(1, maxImage, str("1.0"))); r.data[0] != 0 {
			t.Errorf("%x", r.data)
		}
	})
	t.Run("another component in the table is answered and not taken", func(t *testing.T) {
		u := newUpdater(t)
		u.to(1, 0)
		for _, bad := range [][]byte{passTable(1, message.ClassFirmware, 2), passTable(1, 0xffff, 1)} {
			if r := u.update(message.CmdPassComponentTable, bad); r.code != 0 || !bytes.Equal(r.data, []byte{1, 6}) {
				t.Errorf("%#x %x", r.code, r.data)
			}
		}
	})
	t.Run("a table of two components is not begun", func(t *testing.T) {
		u := newUpdater(t)
		if r := u.update(message.CmdRequestUpdate, requestUpdate(64, 2, "s")); r.code != message.UnableToInitiate {
			t.Errorf("%#x", r.code)
		}
	})
}

func TestApply(t *testing.T) {
	result := func(u *updater, r reply) byte {
		u.t.Helper()
		s := u.one(r, message.CmdApplyComplete)
		return s.data[0]
	}
	apply := func(u *updater, on func(*fakePart, string)) reply {
		u.t.Helper()
		s := u.to(4, 100)
		u.part.onFlash = on
		return u.respond(s, 0, nil)
	}
	applying := func(p *fakePart, _ string) { p.state.Applying = true }
	t.Run("ApplyComplete goes when the apply lands", func(t *testing.T) {
		u := newUpdater(t)
		if r := apply(u, applying); r.then != nil || len(u.part.flashed) != 1 || u.part.flashed[0] != "2.0" {
			t.Fatalf("%+v, flashed %q", r.then, u.part.flashed)
		}
		u.d.changed(u.now)
		if r := u.sort(u.got()); r.then != nil {
			t.Fatalf("still applying: %+v", r.then)
		}
		u.status() // the agent asking does not start its timer over
		u.pass(200 * time.Second)
		if cur, _, _ := u.status(); cur != 5 {
			t.Fatalf("the part's own time counts against the agent: state %d", cur)
		}
		u.part.state = State{Active: "1.0", Pending: "2.0"}
		u.d.changed(u.now)
		s := u.one(u.sort(u.got()), message.CmdApplyComplete)
		if !bytes.Equal(s.data, []byte{0, 0, 0}) {
			t.Errorf("%x", s.data)
		}
		u.respond(s, 0, nil)
		if cur, _, _ := u.status(); cur != 2 {
			t.Errorf("state %d", cur)
		}
	})
	t.Run("a rule of no reset makes it active at once", func(t *testing.T) {
		u := newUpdater(t)
		r := apply(u, func(p *fakePart, v string) { p.state.Active = v })
		if result(u, r) != 0 {
			t.Errorf("%+v", r.then)
		}
	})
	t.Run("a cut that leaves the other image ends with 2 and stays", func(t *testing.T) {
		u := newUpdater(t)
		apply(u, applying)
		u.part.state = State{Active: "2.0", FellBack: true}
		u.d.changed(u.now)
		s := u.one(u.sort(u.got()), message.CmdApplyComplete)
		if s.data[0] != 2 {
			t.Errorf("%x", s.data)
		}
		u.respond(s, 0, nil)
		if cur, _, _ := u.status(); cur != 5 {
			t.Errorf("state %d", cur)
		}
	})
	t.Run("a flash the part refuses ends with 2", func(t *testing.T) {
		u := newUpdater(t)
		s := u.to(4, 100)
		u.part.noFlash = true
		if r := u.respond(s, 0, nil); result(u, r) != 2 {
			t.Errorf("%+v", r.then)
		}
	})
	t.Run("a part gone dark says nothing and refuses its address", func(t *testing.T) {
		u := newUpdater(t)
		apply(u, applying)
		u.part.state = State{Gone: true}
		u.d.changed(u.now)
		if !u.d.Start(false) {
			t.Error("the device's own look silenced it: only Changed does")
		}
		u.d.Changed()
		if r := u.sort(u.got()); r.then != nil || u.d.Start(false) {
			t.Errorf("%+v", r.then)
		}
	})
	t.Run("a cancel after the apply leaves the image pending and not shown", func(t *testing.T) {
		u := newUpdater(t)
		u.to(5, 100)
		u.applied()
		u.update(message.CmdCancelUpdate, nil)
		if u.part.state.Pending != "2.0" {
			t.Error("the part was changed")
		}
		r := u.update(message.CmdGetFirmwareParameters, nil)
		if !bytes.Equal(r.data, wantParams(t, "1.0", "", 4)) {
			t.Errorf("%x", r.data)
		}
	})
}

// restart has Run begin again and end at once, as it does where the emulator of the BMC is started anew.
func (u *updater) restart() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	u.d.cfg.Clock = clock.NewDriven(u.now)
	u.d.Run(ctx, nil)
}

func TestPower(t *testing.T) {
	t.Run("power and the update", func(t *testing.T) {
		begun := func(t *testing.T) *updater {
			u := newUpdater(t)
			u.control(mctp.CmdSetEID, 0, devEID)
			u.ask(message.TypeBase, message.CmdSetTID, []byte{4})
			u.to(3, 100)
			return u
		}
		t.Run("a device whose BMC alone restarts keeps its IDs and its update", func(t *testing.T) {
			u := begun(t)
			u.restart()
			cur, _, _ := u.status()
			r := u.ask(message.TypeBase, message.CmdGetTID, nil)
			if cur != 3 || u.d.eid != devEID || !bytes.Equal(r.data, []byte{4}) {
				t.Errorf("state %d, EID %d, TID %x", cur, u.d.eid, r.data)
			}
		})
		t.Run("a device that lost power begins as a new one, without what it had taken", func(t *testing.T) {
			u := begun(t)
			u.deliverQueued(u.msg(mctp.TypeControl, []byte{0x81, mctp.CmdSetEID, 0, devEID}))
			u.d.PowerLost()
			if u.write(getEID(t)) {
				t.Error("a device without power took a frame")
			}
			u.restart()
			if len(u.d.queue) != 0 {
				t.Error("a frame taken before the loss is still to be answered")
			}
			if eid := u.control(mctp.CmdGetEID); eid[1] != 0 {
				t.Errorf("EID %x", eid)
			}
			cur, prev, reason := u.status()
			if cur != 0 || prev != 0 || reason != 0 {
				t.Errorf("state %d after %d for %d", cur, prev, reason)
			}
			if r := u.ask(message.TypeBase, message.CmdGetTID, nil); !bytes.Equal(r.data, []byte{0}) {
				t.Errorf("TID %x", r.data)
			}
			if r := u.pass(time.Hour); r.then != nil {
				t.Errorf("a new device asks: %+v", r.then)
			}
		})
	})
}

func TestAgent(t *testing.T) {
	t.Run("the agent that asks", func(t *testing.T) {
		t.Run("another requester's query does not take the device's requests", func(t *testing.T) {
			u := newUpdater(t)
			first := u.to(3, 3000)
			other := u.msg(mctp.TypePLDM, request(30, message.TypeUpdate, message.CmdQueryDeviceIdentifiers, nil))
			other.SrcEID = bmcEID + 1
			u.deliver(other)
			u.got()
			u.one(u.respond(first, message.Success, chunk(first, image(3000))), message.CmdRequestFirmwareData)
		})
		t.Run("an answer of another than the agent is not taken", func(t *testing.T) {
			u := newUpdater(t)
			first := u.to(3, 3000)
			h := message.Header{Instance: first.h.Instance, Type: first.h.Type, Command: first.h.Command}
			other := u.msg(mctp.TypePLDM, append(append(h.Append(nil), 0), chunk(first, image(3000))...))
			other.SrcEID, other.TagOwner, other.Tag = bmcEID+1, false, first.tag
			u.deliver(other)
			if out := u.got(); out != nil || u.d.offset != 0 {
				t.Errorf("taken, and followed by %+v", out)
			}
			u.dropped(errUnasked, 1)
		})
	})
}
