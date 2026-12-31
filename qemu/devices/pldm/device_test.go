// SPDX-License-Identifier: BSD-3-Clause

package pldm

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/clock/clocktest"
	"github.com/sineferro/libhootl/qemu/devices/i2c"
	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/mctp"
	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/message"
)

// dropped is how often each class was dropped, as the log names it once.
func (u *updater) dropped(class error, want int) {
	u.t.Helper()
	u.d.flush()
	if got := u.d.dropped(class); got != want {
		u.t.Errorf("%v dropped %d times, want %d", class, got, want)
	}
	n := 0
	for _, l := range u.logs {
		if strings.Contains(l, class.Error()) {
			n++
		}
	}
	if n != min(want, 1) {
		u.t.Errorf("%v is logged %d times, in %q", class, n, u.logs)
	}
}

func getEID(t testing.TB) []byte {
	return frames(t, mctp.Message{SrcEID: bmcEID, TagOwner: true, Type: mctp.TypeControl, Body: []byte{0x81, 2}})[0]
}

// spoil is the frame with byte at changed, and its check byte put right where fix.
func spoil(f []byte, at int, x byte, fix bool) []byte {
	out := slices.Clone(f)
	out[at] ^= x
	if fix {
		c := byte(0)
		for _, b := range append([]byte{devAddr << 1}, out[:len(out)-1]...) {
			c ^= b
			for range 8 {
				if c&0x80 != 0 {
					c = c<<1 ^ 7
				} else {
					c <<= 1
				}
			}
		}
		out[len(out)-1] = c
	}
	return out
}

// spoiled are the edits of a good frame that the device drops.
var spoiled = []struct {
	name    string
	at      int
	x       byte
	fix     bool
	dropped error
}{
	{"a bad check byte", 2, 2, false, mctp.ErrPEC},
	{"another command", 0, 1, true, mctp.ErrCommand},
	{"a wrong count", 1, 1, true, mctp.ErrCount},
	{"a source not marked", 2, 1, true, mctp.ErrSource},
	{"an EID not its own", 4, 0x22, true, errElsewhere},
}

func TestTarget(t *testing.T) {
	t.Run("a good frame is taken and answered", func(t *testing.T) {
		u := newUpdater(t)
		if !u.write(getEID(t)) {
			t.Fatal("refused")
		}
		u.pump()
		if out := u.got(); len(out) != 1 || !bytes.Equal(out[0].Body, []byte{1, 2, 0, 0, 0, 0}) {
			t.Errorf("answered %+v", out)
		}
	})
	for _, row := range spoiled {
		t.Run(row.name+" is dropped, by its class, once logged", func(t *testing.T) {
			u := newUpdater(t)
			for range 2 {
				u.write(spoil(getEID(t), row.at, row.x, row.fix))
				u.pump()
			}
			if out := u.got(); out != nil {
				t.Errorf("answered %+v", out)
			}
			u.dropped(row.dropped, 2)
		})
	}
	t.Run("the byte past the longest frame is refused and nothing is handed on", func(t *testing.T) {
		u := newUpdater(t)
		u.d.Start(false)
		for i := range mctp.MaxFrame {
			if !u.d.Write(0x0f) {
				t.Fatalf("byte %d refused", i)
			}
		}
		if u.d.Write(0) {
			t.Error("the 259th byte after the address was taken")
		}
		u.d.Stop()
		if len(u.d.queue) != 0 {
			t.Error("an overlong frame was handed on")
		}
		u.dropped(mctp.ErrFrameSize, 1)
	})
	t.Run("a read is refused, and what was written before it is not a frame", func(t *testing.T) {
		u := newUpdater(t)
		u.d.Start(false)
		u.d.Write(0x0f)
		if u.d.Start(true) {
			t.Error("a read was taken")
		}
		if got := u.d.Read(); got != 0xff {
			t.Errorf("Read = %#x", got)
		}
		u.d.Stop()
		if len(u.d.queue) != 0 {
			t.Error("handed on")
		}
	})
	t.Run("a dark part refuses its address and says nothing", func(t *testing.T) {
		u := newUpdater(t)
		u.part.state.Gone = true
		u.d.Changed()
		if u.d.Start(false) {
			t.Error("the start was taken")
		}
		u.part.state.Gone = false
		u.d.Changed()
		if !u.d.Start(false) {
			t.Error("the start was refused once the part was back")
		}
	})
}

// long is a RequestUpdate of three packets.
func long(u *updater) mctp.Message {
	u.inst++
	return u.msg(mctp.TypePLDM, request(u.inst&0x1f, message.TypeUpdate, message.CmdRequestUpdate,
		requestUpdate(64, 1, strings.Repeat("v", 150))))
}

func TestAssembly(t *testing.T) {
	t.Run("assembly at the device", func(t *testing.T) {
		t.Run("a message of three packets is answered once", func(t *testing.T) {
			u := newUpdater(t)
			m := long(u)
			if n := len(frames(t, m)); n != 3 {
				t.Fatalf("%d packets", n)
			}
			u.deliver(m)
			if r := u.sort(u.got()); r.absent || r.code != message.Success {
				t.Errorf("answered %+v", r)
			}
		})
		for _, row := range []struct {
			name  string
			send  func(u *updater, f [][]byte)
			class error
		}{
			{"a gap", func(u *updater, f [][]byte) { u.write(f[0]); u.write(f[2]) }, mctp.ErrSequence},
			{"a middle without a start", func(u *updater, f [][]byte) { u.write(f[1]) }, mctp.ErrNoStart},
			{"a second of silence", func(u *updater, f [][]byte) {
				u.write(f[0])
				u.pump()
				u.now = u.now.Add(time.Second)
				u.write(f[1])
			}, mctp.ErrIdle},
		} {
			t.Run(row.name+" drops the message, by its class", func(t *testing.T) {
				u := newUpdater(t)
				row.send(u, frames(t, long(u)))
				u.pump()
				if out := u.got(); out != nil {
					t.Errorf("answered %+v", out)
				}
				u.dropped(row.class, 1)
			})
		}
		t.Run("a message begun again is counted and the new one answered", func(t *testing.T) {
			u := newUpdater(t)
			u.write(frames(t, long(u))[0])
			u.pump()
			u.deliver(long(u))
			if r := u.sort(u.got()); r.absent || r.code != message.Success {
				t.Errorf("answered %+v", r)
			}
			u.dropped(mctp.ErrRestart, 1)
		})
		t.Run("a message that completes beside a drop is answered and the drop counted", func(t *testing.T) {
			u := newUpdater(t)
			u.write(frames(t, long(u))[0])
			u.pump()
			u.now = u.now.Add(time.Second)
			if got := u.control(mctp.CmdGetEID); len(got) != 4 {
				t.Errorf("answered %x", got)
			}
			u.dropped(mctp.ErrIdle, 1)
		})
		t.Run("a message past 2 KiB is dropped and nothing of it is kept", func(t *testing.T) {
			u := newUpdater(t)
			m := u.msg(mctp.TypePLDM, make([]byte, mctp.MaxMessage-1))
			f := frames(t, m)
			for _, b := range f[:len(f)-1] {
				u.write(b)
				u.pump()
			}
			last, err := mctp.DecodeFrame(devAddr, f[len(f)-1])
			if err != nil {
				t.Fatal(err)
			}
			last.Packet.EOM = false
			over := last
			over.Packet.Seq, over.Packet.Payload = (last.Packet.Seq+1)&3, []byte{0}
			for _, x := range []mctp.Frame{last, over} {
				b, err := x.Append(nil)
				if err != nil {
					t.Fatal(err)
				}
				u.write(b)
				u.pump()
			}
			if out := u.got(); out != nil {
				t.Errorf("answered %+v", out)
			}
			u.dropped(mctp.ErrTooLong, 1)
		})
	})
}

func TestControl(t *testing.T) {
	t.Run("control at the device", func(t *testing.T) {
		u := newUpdater(t)
		want := func(what string, got []byte, want ...byte) {
			t.Helper()
			if !bytes.Equal(got, want) {
				t.Errorf("%s = %x, want %x", what, got, want)
			}
		}
		want("Get EID before", u.control(mctp.CmdGetEID), 0, 0, 0, 0)
		want("Set EID of op 3", u.control(mctp.CmdSetEID, 3, 9), 2)
		want("Set EID of 0", u.control(mctp.CmdSetEID, 0, 0), 2)
		want("Set EID of 0xFF", u.control(mctp.CmdSetEID, 1, 0xff), 2)
		want("Set EID of one byte", u.control(mctp.CmdSetEID, 0), 3)
		want("Get EID after refusals", u.control(mctp.CmdGetEID), 0, 0, 0, 0)
		want("Set EID", u.control(mctp.CmdSetEID, 0, devEID), 0, 0, devEID, 0)
		want("Get EID after", u.control(mctp.CmdGetEID), 0, devEID, 0, 0)
		want("Force EID", u.control(mctp.CmdSetEID, 1, 10), 0, 0, 10, 0)
		want("UUID", u.control(mctp.CmdGetUUID), append([]byte{0}, uuidBytes[:]...)...)
		base := []byte{0, 4, 0xf1, 0xf0, 0xff, 0, 0xf1, 0xf1, 0xff, 0, 0xf1, 0xf2, 0xff, 0, 0xf1, 0xf3, 0xf3, 0}
		want("versions of the base", u.control(mctp.CmdGetVersions, 0xff), base...)
		want("versions of control", u.control(mctp.CmdGetVersions, 0), base...)
		want("versions of PLDM", u.control(mctp.CmdGetVersions, 1), 0, 1, 0xf1, 0xf0, 0xf0, 0)
		want("versions of another type", u.control(mctp.CmdGetVersions, 7), mctp.TypeUnsupported)
		want("types", u.control(mctp.CmdGetMessageTypes), 0, 1, 1)
		want("an unknown command", u.control(0x15), 5)
		for _, flags := range []byte{0x01, 0xc1} {
			u.deliver(u.msg(mctp.TypeControl, []byte{flags, mctp.CmdGetEID}))
			if out := u.got(); out != nil {
				t.Errorf("flags %#x answered %+v", flags, out)
			}
		}
		u.dropped(mctp.ErrFlags, 2)
		u.deliver(u.msg(0x7e, []byte{1, 2}))
		if out := u.got(); out != nil {
			t.Errorf("another message type answered %+v", out)
		}
		u.dropped(errType, 1)
	})
}

// baseAsks are requests of the base type in turn, and their answers.
var baseAsks = []struct {
	what     string
	typ, cmd uint8
	data     []byte
	code     uint8
	want     []byte
}{
	{"GetTID before", message.TypeBase, message.CmdGetTID, nil, 0, []byte{0}},
	{"SetTID of 0", message.TypeBase, message.CmdSetTID, []byte{0}, message.InvalidData, nil},
	{"SetTID", message.TypeBase, message.CmdSetTID, []byte{4}, 0, nil},
	{"GetTID after", message.TypeBase, message.CmdGetTID, nil, 0, []byte{4}},
	{"types", message.TypeBase, message.CmdGetTypes, nil, 0, []byte{0x21, 0, 0, 0, 0, 0, 0, 0}},
	{"version of base", message.TypeBase, message.CmdGetVersion, []byte{0, 0, 0, 0, 1, 0}, 0,
		versionAnswer(0x00, 0xf1, 0xf2, 0xf1)},
	{"version of update", message.TypeBase, message.CmdGetVersion, []byte{0, 0, 0, 0, 1, 5}, 0,
		versionAnswer(0x00, 0xf0, 0xf0, 0xf1)},
	{"version of another type", message.TypeBase, message.CmdGetVersion, []byte{0, 0, 0, 0, 1, 2}, message.InvalidTypeQuery, nil},
	{"version of a next part", message.TypeBase, message.CmdGetVersion, []byte{0, 0, 0, 0, 0, 0}, message.InvalidOperation, nil},
	{"commands of base", message.TypeBase, message.CmdGetCommands, commandsOf(0, message.VersionBase), 0, commandBits(0x3e)},
	{"commands of update", message.TypeBase, message.CmdGetCommands, commandsOf(5, message.VersionUpdate), 0,
		commandBits(0x06, 0, 0x19, 0x3c)},
	{"commands of another type", message.TypeBase, message.CmdGetCommands, commandsOf(2, message.VersionBase),
		message.InvalidTypeQuery, nil},
	{"commands of another version", message.TypeBase, message.CmdGetCommands, commandsOf(5, message.VersionBase),
		message.InvalidVersionQuery, nil},
	{"an unknown type", 2, 1, nil, message.InvalidType, nil},
	{"an unknown command", message.TypeBase, 0x3f, nil, message.UnsupportedCommand, nil},
	{"a short request", message.TypeBase, message.CmdSetTID, nil, message.InvalidLength, nil},
}

func versionAnswer(v ...byte) []byte {
	return binary.LittleEndian.AppendUint32(append([]byte{0, 0, 0, 0, 5}, v...), crc32.ChecksumIEEE(v))
}

func commandBits(bits ...byte) []byte { return append(bits, make([]byte, 32-len(bits))...) }

func commandsOf(typ uint8, v uint32) []byte { return binary.LittleEndian.AppendUint32([]byte{typ}, v) }

func TestBase(t *testing.T) {
	u := newUpdater(t)
	want := func(what string, r reply, code uint8, data ...byte) {
		t.Helper()
		if r.absent || r.code != code || !bytes.Equal(r.data, data) {
			t.Errorf("%s = %#x %x (absent %v), want %#x %x", what, r.code, r.data, r.absent, code, data)
		}
	}
	for _, a := range baseAsks {
		want(a.what, u.ask(a.typ, a.cmd, a.data), a.code, a.want...)
	}
	t.Run("a retried request has the same answer and is not done again", func(t *testing.T) {
		u := newUpdater(t)
		m := u.msg(mctp.TypePLDM, request(7, message.TypeUpdate, message.CmdRequestUpdate, requestUpdate(64, 1, "s")))
		u.deliver(m)
		first := u.sort(u.got())
		u.deliver(m)
		second := u.sort(u.got())
		if first.code != message.Success || !bytes.Equal(first.raw, second.raw) {
			t.Errorf("answers %x and %x", first.raw, second.raw)
		}
		u.now = u.now.Add(6 * time.Second)
		u.deliver(m)
		if r := u.sort(u.got()); r.code != message.AlreadyInUpdateMode {
			t.Errorf("after the instance expired: %#x", r.code)
		}
		refused := u.msg(mctp.TypePLDM, request(9, message.TypeUpdate, message.CmdRequestUpdate, requestUpdate(64, 2, "s")))
		u.deliver(refused)
		if r := u.sort(u.got()); r.code != message.AlreadyInUpdateMode {
			t.Fatalf("in update mode: %#x", r.code)
		}
		u.update(message.CmdCancelUpdate, nil)
		u.deliver(refused)
		if r := u.sort(u.got()); r.code != message.UnableToInitiate {
			t.Errorf("a refusal was remembered: %#x", r.code)
		}
	})
	t.Run("a request again after the state changed is done again", func(t *testing.T) {
		u := newUpdater(t)
		m := u.msg(mctp.TypePLDM, request(7, message.TypeUpdate, message.CmdRequestUpdate, requestUpdate(64, 1, "s")))
		u.deliver(m)
		u.got()
		u.deliver(u.msg(mctp.TypePLDM, request(8, message.TypeUpdate, message.CmdCancelUpdate, nil)))
		u.got()
		u.deliver(m)
		if r := u.sort(u.got()); r.code != message.Success {
			t.Fatalf("RequestUpdate after the cancel: %#x", r.code)
		}
		if cur, _, _ := u.status(); cur != learn {
			t.Errorf("after RequestUpdate, cancel and RequestUpdate the state is %d", cur)
		}
	})
	t.Run("a request that changes nothing is answered from the state of its time", func(t *testing.T) {
		u := newUpdater(t)
		get := u.msg(mctp.TypePLDM, request(30, message.TypeBase, message.CmdGetTID, nil))
		u.deliver(get)
		if r := u.sort(u.got()); r.code != message.Success || !bytes.Equal(r.data, []byte{0}) {
			t.Fatalf("GetTID before = %#x %x", r.code, r.data)
		}
		if r := u.ask(message.TypeBase, message.CmdSetTID, []byte{4}); r.code != message.Success {
			t.Fatalf("SetTID = %#x", r.code)
		}
		u.deliver(get)
		if r := u.sort(u.got()); r.code != message.Success || !bytes.Equal(r.data, []byte{4}) {
			t.Errorf("GetTID again after SetTID = %#x %x", r.code, r.data)
		}
		params := u.msg(mctp.TypePLDM, request(31, message.TypeUpdate, message.CmdGetFirmwareParameters, nil))
		u.deliver(params)
		u.got()
		u.part.state.Active = "1.1"
		u.deliver(params)
		if r := u.sort(u.got()); r.code != message.Success || !bytes.Equal(r.data, wantParams(t, "1.1", "", 4)) {
			t.Errorf("GetFirmwareParameters again after the part changed = %#x %x", r.code, r.data)
		}
	})
}

// The answers of the last eight requests are kept, so that a controller that asks more and more takes no more memory.
func TestAnswersKept(t *testing.T) {
	for others, want := range map[int]byte{7: 7, 8: 100} {
		u := newUpdater(t)
		set := func(instance, tid uint8) {
			u.deliver(u.msg(mctp.TypePLDM, request(instance, message.TypeBase, message.CmdSetTID, []byte{tid})))
			u.got()
		}
		set(0, 100)
		for i := range uint8(others) {
			set(i+1, i+1)
		}
		set(0, 100)
		if r := u.ask(message.TypeBase, message.CmdGetTID, nil); !bytes.Equal(r.data, []byte{want}) {
			t.Errorf("a request again after %d others leaves the TID %x, want %d", others, r.data, want)
		}
	}
}

// What Run sends while an update waits for the controller's data: an answer of four frames to a request that is in the queue,
// its own request twice more, and three times that the transfer has failed. A part that is dark says nothing of it.
func TestRunSends(t *testing.T) {
	for _, c := range []struct {
		name  string
		start func(u *updater)
		first func(u *updater) // as the first frame is sent
		want  int
	}{
		{"with power", nil, nil, 9},
		{"power that is lost before the second", nil, func(u *updater) { u.d.PowerLost() }, 1},
		{"a part that is gone before the second", nil, func(u *updater) { u.part.state.Gone = true; u.d.Changed() }, 1},
		{"a part that is gone from the start", func(u *updater) { u.part.state.Gone = true }, nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := newUpdater(t)
				u.now = time.Now()
				u.part.state.Active = strings.Repeat("v", 70)
				u.to(3, 100)
				u.deliverQueued(u.msg(mctp.TypePLDM, request(9, message.TypeUpdate, message.CmdGetFirmwareParameters, nil)))
				if c.start != nil {
					c.start(u)
				}
				var sent atomic.Int32
				ctx, cancel := context.WithCancel(t.Context())
				go u.d.run(ctx, func(context.Context, []byte) error {
					if sent.Add(1) == 1 && c.first != nil {
						c.first(u)
					}
					return nil
				})
				time.Sleep(time.Hour)
				if got := int(sent.Load()); got != c.want {
					t.Errorf("it sent %d frames, want %d", got, c.want)
				}
				if taken := u.d.Start(false); taken != (c.want == 9) {
					t.Errorf("it takes a frame: %v", taken)
				}
				cancel()
				synctest.Wait()
			})
		})
	}
}

// returning is a part that is gone at the first look, and back before Run has done anything with that.
type returning struct {
	fakePart
	d     *Device
	looks int
}

func (p *returning) State() State {
	if p.looks++; p.looks > 1 {
		return State{}
	}
	p.d.Changed()
	return State{Gone: true}
}

func TestRunStartsAsThePartReturns(t *testing.T) {
	u := newUpdater(t)
	u.d.Bind(&returning{d: u.d})
	u.restart()
	if !u.d.Start(false) {
		t.Error("the device is silent for a part that is back")
	}
}

// The end of Run frees the bus for others.
func TestRunLetsTheBusGo(t *testing.T) {
	u := newUpdater(t)
	u.deliverQueued(u.msg(mctp.TypeControl, []byte{0x81, mctp.CmdGetEID}))
	near, far := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		u.d.Run(ctx, func(context.Context) (net.Conn, error) { return near, nil })
	}()
	stops := make(chan struct{}, 1)
	served := make(chan error, 1)
	go func() { served <- i2c.Serve(far, sink{stops}) }()
	<-stops
	cancel()
	<-ended
	if _, err := near.Write([]byte{0}); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("the connection after Run: %v", err)
	}
	<-served
}

// sink takes all that is written to it.
type sink struct{ stops chan struct{} }

func (sink) Start(read bool) bool { return !read }
func (sink) Write(byte) bool      { return true }
func (sink) Read() byte           { return 0xff }
func (s sink) Stop()              { s.stops <- struct{}{} }

// A Config without a Log is told nothing.
func TestNoLog(t *testing.T) {
	d := New(Config{Address: devAddr, Controller: bmcAddr})
	d.drop(errQueue)
	d.flush()
	if d.dropped(errQueue) != 1 {
		t.Error("what was dropped is not counted")
	}
}

func TestBrokenInput(t *testing.T) {
	u := newUpdater(t)
	secret := []byte("SECRETSECRETSECRET")
	u.write(secret)
	u.write(spoil(getEID(t), 2, 2, false))
	u.pump()
	u.deliver(u.msg(mctp.TypePLDM, secret[:2]))
	u.deliver(u.msg(mctp.TypeControl, secret))
	u.d.flush()
	if len(u.logs) < 3 {
		t.Fatalf("logged %q", u.logs)
	}
	for _, l := range u.logs {
		if strings.Contains(l, "SECRET") || strings.Contains(l, "53 45") || strings.Contains(l, "5345") {
			t.Errorf("a line quotes the input: %q", l)
		}
	}
}

// TestRecorded plays the BMC's side of an update that a BMC's own firmware daemons ran against this device. The exchange
// carries no times, and nothing the device said in it came of a timer, so the replay's time stands still.
func TestRecorded(t *testing.T) {
	file, err := os.ReadFile(filepath.Join("testdata", "pldm-update.txt"))
	if err != nil {
		t.Fatal(err)
	}
	u := newUpdater(t)
	// The device and the part as they were for that exchange; a host reset is what realises the part's image.
	u.d = New(Config{Address: devAddr, Controller: bmcAddr, IANA: 32473, Component: 1,
		UUID: [16]byte{0x6f, 0x9c, 0x2b, 0x7e, 0x1a, 0x4d, 0x4c, 0x3b, 0x9f, 0x2e, 0x5d, 0x8a, 0x1b, 0x0c, 0x7e, 0x43},
		Log:  slog.New(u.lines())})
	u.part.state = State{Active: "3.0", Methods: 1 << 3}
	u.d.Bind(u.part)

	var said [][]byte // by the device, and not yet matched
	answers := 0
	for i, line := range strings.Split(strings.TrimSuffix(string(file), "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		way, text, _ := strings.Cut(line, " ")
		frame, err := hex.DecodeString(text)
		if err != nil || len(frame) == 0 || way != ">" && way != "<" {
			t.Fatalf("line %d is no frame", i+1)
		}
		if way == ">" {
			if len(said) != 0 {
				t.Fatalf("before line %d the device said %d frames more than were recorded: %x", i+1, len(said), said[0])
			}
			if !u.write(frame) {
				t.Fatalf("line %d: the frame was refused", i+1)
			}
			u.pump()
			said = u.d.take()
			continue
		}
		if len(said) == 0 {
			t.Fatalf("line %d: the device said nothing, want %x", i+1, frame)
		}
		if !bytes.Equal(said[0], frame) {
			t.Fatalf("line %d: the device said\n%x\nwant\n%x", i+1, said[0], frame)
		}
		said, answers = said[1:], answers+1
	}
	u.d.flush()
	if len(said) != 0 || answers == 0 || len(u.logs) != 0 || !slices.Equal(u.part.flashed, []string{"3.1"}) {
		t.Errorf("%d frames left over, %d matched, logged %q, flashed %q", len(said), answers, u.logs, u.part.flashed)
	}
}

// A request of the device's is sent again once it has waited its time, whatever the clock is advanced by while the timer of
// that wait is armed: all of it, or some.
func TestRunArmedAsTheClockMoves(t *testing.T) {
	for _, during := range []time.Duration{2 * time.Second, time.Second} {
		u := newUpdater(t)
		clk := clocktest.NewStepping(u.now)
		queue := func(cmd uint8, data []byte) {
			u.inst++
			u.deliverQueued(u.msg(mctp.TypePLDM, request(u.inst&0x1f, message.TypeUpdate, cmd, data)))
		}
		asked := make(chan struct{}, 8)
		answers, requests := 0, 0
		send := func(_ context.Context, b []byte) error {
			f, err := mctp.DecodeFrame(bmcAddr, b)
			if err != nil {
				return err
			}
			m, done, err := u.re.Add(f, u.now)
			switch {
			case err != nil || !done:
				return err
			case m.TagOwner:
				if requests++; requests == 1 {
					clk.Next(during)
				}
				asked <- struct{}{}
				return nil
			}
			switch answers++; answers {
			case 1:
				queue(message.CmdPassComponentTable, passTable(5, message.ClassFirmware, 1))
			case 2:
				queue(message.CmdUpdateComponent, updateComponent(1, 4096, str("2.0")))
			}
			return nil
		}
		queue(message.CmdRequestUpdate, requestUpdate(4096, 1, "set"))
		ctx, cancel := context.WithCancel(t.Context())
		stopped := make(chan struct{})
		u.d.cfg.Clock = clk
		go func() { u.d.run(ctx, send); close(stopped) }()
		wait := func(what string) {
			select {
			case <-asked:
			case <-time.After(30 * time.Second):
				t.Errorf("advanced by %v as it was armed, and to 2s: no %s", during, what)
			}
		}
		wait("request")
		if during < 2*time.Second {
			if err := clk.BlockUntil(1, 30*time.Second); err != nil {
				t.Fatal(err)
			}
			clk.Advance(2*time.Second - during)
		}
		wait("request sent again")
		cancel()
		<-stopped
	}
}

func (d *Device) dropped(class error) int {
	d.dmu.Lock()
	defer d.dmu.Unlock()
	return d.drops[class]
}
