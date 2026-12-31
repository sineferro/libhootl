// SPDX-License-Identifier: BSD-3-Clause

package vfiouser

import (
	"bytes"
	"errors"
	"hash/crc32"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/pcie/configspace"
)

// config reads and writes four bytes of a function's configuration space, as a machine does.
func config(f *Function, at uint64) uint32 {
	b := []byte{0xa5, 0xa5, 0xa5, 0xa5}
	f.Read(RegionConfig, at, b)
	return le.Uint32(b)
}

func setConfig(f *Function, at uint64, v uint32) { f.Write(RegionConfig, at, pack(v)) }

const (
	command   = 4
	enabled   = 6 // memory, and a master of the bus
	control   = 0x68
	resetBit  = 1 << 15
	errorsAre = 0x110
	badTLP    = 1 << 6
)

// attached gives a function that a machine has set up, with an error on record.
func attached(t *testing.T) (*Function, *fake) {
	t.Helper()
	d := &fake{bar: make([]byte, 4096), detached: make(chan struct{}, 1)}
	f := d.function()
	f.Attach(&Host{})
	d.did = nil
	setConfig(f, command, enabled)
	if err := f.RaiseError("bad-tlp"); err != nil {
		t.Fatal(err)
	}
	if !d.master || config(f, errorsAre) != badTLP {
		t.Fatalf("it is a master: %t, and has the errors %#x", d.master, config(f, errorsAre))
	}
	return f, d
}

func TestFunctionReset(t *testing.T) {
	for name, c := range map[string]struct {
		reset func(*Function)
		want  string
	}{
		"of the bus":      {(*Function).Reset, "quiesce reset(bus:true) resume"},
		"of the function": {func(f *Function) { setConfig(f, control, resetBit) }, "quiesce reset(bus:false) resume"},
	} {
		f, d := attached(t)
		if c.reset(f); d.history() != c.want {
			t.Errorf("a reset %s: the device had %q, want %q", name, d.history(), c.want)
		}
		if config(f, command)&enabled != 0 || config(f, errorsAre) != badTLP || d.master {
			t.Errorf("after a reset %s the command register is %#x, the errors %#x, and the device a master: %t", name,
				config(f, command), config(f, errorsAre), d.master)
		}
	}
}

// become is a device that is another one once it is reset.
type become struct {
	Nothing
	f *Function
}

func (b *become) OnReset(bool) { b.f.Describe(configspace.Description{Vendor: 2}) }

func TestDescribeInReset(t *testing.T) {
	d := &become{}
	d.f = NewFunction(configspace.Description{Vendor: 1}, d)
	before := config(d.f, 0)
	if d.f.Reset(); before != 1 || config(d.f, 0) != 2 {
		t.Errorf("it was %#x, and is %#x", before, config(d.f, 0))
	}
}

func TestFunctionPowerCycle(t *testing.T) {
	f, d := attached(t)
	f.SetLink(0, 0)
	for name, power := range map[string]func(){"a power cycle": f.PowerCycle, "another machine": func() { f.Attach(&Host{}) }} {
		setConfig(f, command, enabled)
		f.FallOff()
		power()
		if f.Off() || config(f, command)&enabled != 0 || config(f, errorsAre) != 0 || d.master {
			t.Errorf("after %s it is off: %t, its command register %#x, its errors %#x, and it is a master: %t", name, f.Off(),
				config(f, command), config(f, errorsAre), d.master)
		}
	}
}

// off is a device that has its power from elsewhere, and is off.
type off struct {
	fake
	f *Function
}

func (o *off) OnAttach(h *Host) {
	o.fake.OnAttach(h)
	o.f.FallOff()
}

// The next machine finds nothing of the one before it, and the device does not have to see to that.
func TestAttachResets(t *testing.T) {
	d := &fake{}
	if d.function().Attach(&Host{}); d.history() != anew {
		t.Errorf("a device that is attached has %q, want %q", d.history(), anew)
	}
	o := &off{}
	o.f = NewFunction(theFake, o)
	if o.f.Attach(&Host{}); o.history() != "attach" || !o.f.Off() {
		t.Errorf("one without power has %q, and is off: %t", o.history(), o.f.Off())
	}
}

func TestFallOff(t *testing.T) {
	f, d := attached(t)
	f.Write(0, 0, []byte{7})
	f.FallOff()
	bar := make([]byte, 4)
	f.Read(0, 0, bar)
	if config(f, 0) != 1<<32-1 || le.Uint32(bar) != 1<<32-1 || !f.Off() || d.master {
		t.Errorf("off the bus it reads %#x, and its BAR % x; it is a master: %t", config(f, 0), bar, d.master)
	}
	f.Write(0, 0, []byte{8})
	setConfig(f, command, enabled)
	setConfig(f, control, resetBit)
	f.Reset()
	if d.bar[0] != 7 || d.history() != "" || d.master {
		t.Errorf("off the bus its device has %d, and had %q; it is a master: %t", d.bar[0], d.history(), d.master)
	}
}

// A snapshot has the function's part without a word of the device about it.
func TestSnapshotAndRestore(t *testing.T) {
	for _, off := range []bool{false, true} {
		f, d := attached(t)
		f.SetLink(3, 4)
		if d.bar[5] = 5; off {
			f.FallOff()
		}
		f.Stop()
		b, err := f.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		o := &fake{bar: make([]byte, 4096)}
		g := o.function()
		g.Stop()
		if err := g.Restore(b); err != nil {
			t.Fatal(err)
		}
		if g.Off() != off || o.master == off || o.bar[5] != 5 || g.save() != f.save() {
			t.Errorf("saved off the bus %t, it is restored as %t, and a master: %t", off, g.Off(), o.master)
		}
		if again, err := g.Snapshot(); err != nil || !bytes.Equal(again, b) {
			t.Errorf("another snapshot comes of it, %v", err)
		}
	}
}

// A link that a function takes is one that its snapshot can be restored with.
func TestEachLinkIsRestored(t *testing.T) {
	restored := 0
	for speed := range 17 {
		for _, width := range []int{0, 1, 2, 3, 4, 8, 12, 16, 32} {
			f, _ := attached(t)
			taken := func() (ok bool) {
				defer func() { ok = recover() == nil }()
				f.SetLink(speed, width)
				return true
			}()
			f.Stop()
			b, err := f.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			g := (&fake{bar: make([]byte, 4096)}).function()
			g.Stop()
			if err := g.Restore(b); err != nil {
				t.Errorf("speed %d and %d lanes, taken %t: %v", speed, width, taken, err)
			}
			if s, w := g.Link(); taken && s == speed && w == width {
				restored++
			}
		}
	}
	if want := (theFake.Speed + 1) * 7; restored != want {
		t.Errorf("%d links were taken and restored, want %d", restored, want)
	}
}

func TestSnapshotsThatDoNotFit(t *testing.T) {
	f, _ := attached(t)
	f.Stop()
	f.SetLink(5, 0)
	good, err := f.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	change := func(at int, v byte) []byte {
		b := bytes.Clone(good)
		b[at] = v
		return b
	}
	sealed := func(b []byte) []byte {
		le.PutUint32(b, crc32.Checksum(b[sumSize:], castagnoli))
		return b
	}
	f.SetLink(1, 1)
	before := f.save()
	for name, c := range map[string]struct {
		state []byte
		want  error
	}{
		"nothing":            {nil, errDamaged},
		"less than a part":   {good[:sumSize+partSize-1], errDamaged},
		"a part cut short":   {sealed(bytes.Clone(good[:sumSize+partSize-1])), errDamaged},
		"the device's end":   {change(len(good)-1, 1), errDamaged},
		"a register":         {change(sumSize+100, 1), errDamaged},
		"another version":    {sealed(change(sumSize, partVersion+1)), errPart},
		"another device's":   {sealed(change(sumSize+4, fakeVersion+1)), errPart},
		"a link too fast":    {sealed(change(sumSize+9, 6)), nil},
		"a link of no width": {sealed(change(sumSize+16, 0xff)), nil},
	} {
		d := f.device.(*fake)
		d.did = nil
		if err := f.Restore(c.state); err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if f.save() != before || len(d.did) != 0 || d.locked {
			t.Errorf("%s: the function has changed, or its device had %v", name, d.did)
		}
	}
	f.device.(*fake).loadFail = true
	if f.Restore(good) == nil || f.save() != before {
		t.Error("a state that the device refuses has changed the function")
	}
}

func TestOnlyAMigratorIsSaved(t *testing.T) {
	f := Plain(configspace.Description{})
	f.Stop()
	if _, err := f.Snapshot(); !errors.Is(err, errNoMigrator) || !errors.Is(f.Restore(nil), errNoMigrator) {
		t.Error("a device that is no Migrator was saved or restored:", err)
	}
	f.Continue()
}

// What another goroutine does to the function while it waits for the lock comes after the snapshot, and after what is restored.
func TestTheLockHoldsBothParts(t *testing.T) {
	f, d := attached(t)
	f.Stop()
	d.unlocked = f.FallOff
	b, err := f.Snapshot()
	if err != nil || !f.Off() {
		t.Fatal(err, f.Off())
	}
	o := &fake{bar: make([]byte, 4096)}
	g := o.function()
	g.Stop()
	if err := g.Restore(b); err != nil || g.Off() {
		t.Errorf("%v, the snapshot has what came after it: %t", err, g.Off())
	}
	o.unlocked = g.FallOff
	if err := g.Restore(b); err != nil || !g.Off() {
		t.Errorf("%v, what came after the snapshot was restored is gone: %t", err, !g.Off())
	}
}

// loads is a device that is described anew by what it loads.
type loads struct {
	fake
	f *Function
}

func (l *loads) Load(b []byte) error {
	is := configspace.Description{Vendor: 0x1234, Vectors: 4, Pending: configspace.Place{Offset: 64},
		BARs: []configspace.BAR{{Size: 4096}}, VFs: &configspace.VFs{Count: 1, BAR: 4096}, Speed: 5, Width: 16}
	l.f.Describe(is)
	return l.fake.Load(b)
}

// What is restored takes writes as the description has it that the device gives in its Load.
func TestDescribeInLoad(t *testing.T) {
	const wantedVFs = 0x190
	f, _ := attached(t)
	f.Stop()
	b, err := f.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	l := &loads{fake: fake{bar: make([]byte, 4096)}}
	l.f = NewFunction(theFake, l)
	l.f.Stop()
	if err := l.f.Restore(b); err != nil {
		t.Fatal(err)
	}
	if setConfig(l.f, wantedVFs, 1); config(l.f, wantedVFs) != 1 || config(l.f, command)&enabled != enabled {
		t.Errorf("the register of the new description is %#x, and the command %#x", config(l.f, wantedVFs), config(l.f, command))
	}
}

func TestStopAndContinue(t *testing.T) {
	const stop, goOn, reset, detach, off, own = "stop", "continue", "reset", "detach", "off", "own"
	does := map[string]func(*Function){stop: (*Function).Stop, goOn: (*Function).Continue, reset: (*Function).Reset,
		detach: (*Function).Detach, off: (*Function).FallOff, own: func(f *Function) { setConfig(f, control, resetBit) }}
	for name, c := range map[string]struct {
		do   []string
		want string
	}{
		"twice each":                     {[]string{stop, stop, goOn, goOn}, "quiesce resume"},
		"never stopped":                  {[]string{goOn, detach}, "detach"},
		"gone while stopped":             {[]string{stop, detach}, "quiesce detach resume"},
		"a reset of the bus":             {[]string{reset}, "quiesce reset(bus:true) resume"},
		"that while stopped":             {[]string{stop, reset}, "quiesce reset(bus:true) resume"},
		"that off the bus":               {[]string{stop, off, reset}, "quiesce resume"},
		"a reset of its own":             {[]string{own}, "quiesce reset(bus:false) resume"},
		"a reset of its own as it stood": {[]string{stop, own}, "quiesce reset(bus:false)"},
	} {
		f, d := attached(t)
		d.did = nil
		for _, do := range c.do {
			does[do](f)
		}
		if got := d.history(); got != c.want {
			t.Errorf("%s: the device had %q, want %q", name, got, c.want)
		}
	}
}

func TestDescribeKeepsWhatAClientWasTold(t *testing.T) {
	for name, change := range map[string]func(*configspace.Description){
		"a BAR":       func(is *configspace.Description) { is.BARs = []configspace.BAR{{Size: 8192}} },
		"the vectors": func(is *configspace.Description) { is.Vectors = 5 },
		"the speed":   func(is *configspace.Description) { is.Speed = 4 },
		"the width":   func(is *configspace.Description) { is.Width = 8 },
		"no rule":     func(is *configspace.Description) { is.Vendor, is.Serial = 7, 7 },
	} {
		f, is := NewFunction(theFake, Nothing{}), theFake
		change(&is)
		func() {
			defer func() {
				if refused := recover() != nil; refused != (name != "no rule") {
					t.Errorf("a description that changes %s is refused: %t", name, refused)
				}
			}()
			f.Describe(is)
		}()
	}
}

// watched notes whether another goroutine could tell it something else while it is told whether it is a master.
type watched struct {
	Nothing
	f           *Function
	told, alone int
}

func (w *watched) OnMaster(bool) {
	if w.told++; w.f.telling.TryLock() {
		w.f.telling.Unlock()
		return
	}
	w.alone++
}

// A machine and an operator may both change whether the device is a master. What the device hears last has to be true.
func TestMasterIsToldInOrder(t *testing.T) {
	d := &watched{}
	d.f = NewFunction(configspace.Description{}, d)
	setConfig(d.f, command, enabled)
	if d.f.PowerCycle(); d.told != 2 || d.alone != 2 {
		t.Errorf("the device was told %d times, want 2, and %d times with no other in between", d.told, d.alone)
	}
}

func TestReadOfNothing(t *testing.T) {
	b := []byte{0xa5}
	if Plain(configspace.Description{BARs: []configspace.BAR{{Size: 16}}}).Read(0, 0, b); b[0] != 0 {
		t.Errorf("it reads %#x, want what no device has filled to be 0", b[0])
	}
}

func TestPlain(t *testing.T) {
	k := startWith(t, Plain(configspace.Description{Vendor: 0x1234, Device: 0x5678,
		BARs: []configspace.BAR{{Size: 1 << 16, Wide: true}, {}, {Size: 4096}}}))
	k.greet()
	for region, size := range map[uint32]uint64{0: 1 << 16, 1: 0, 2: 4096, RegionConfig: 4096} {
		if got := le.Uint64(k.want(0, cmdRegionInfo, pack(32, 0, region, 0, 0, 0, 0, 0))[16:]); got != size {
			t.Errorf("region %d has %d bytes, want %d", region, got, size)
		}
	}
	read := func(offset uint64, region, n uint32) []byte {
		return k.want(0, cmdRegionRead, access(offset, region, n))[16:]
	}
	if got := read(0, RegionConfig, 4); !bytes.Equal(got, []byte{0x34, 0x12, 0x78, 0x56}) {
		t.Errorf("it is % x", got)
	}
	ones := []byte{0xff, 0xff, 0xff, 0xff}
	k.want(0, cmdRegionWrite, access(0x10, RegionConfig, 4, ones...))
	k.want(0, cmdRegionWrite, access(0, 0, 4, ones...))
	if bar, memory := read(0x10, RegionConfig, 4), read(0, 0, 4); le.Uint32(bar) != 0xffff0004 || le.Uint32(memory) != 0 {
		t.Errorf("after a write the BAR is % x and its memory % x", bar, memory)
	}
	const masks, deviceControl = 0x108, 0x68
	k.want(0, cmdRegionWrite, access(masks, RegionConfig, 4, ones...))
	k.want(0, cmdRegionWrite, access(deviceControl, RegionConfig, 2, 0, 0x80))
	if bar, mask := le.Uint32(read(0x10, RegionConfig, 4)), le.Uint32(read(masks, RegionConfig, 4)); bar != 4 || mask == 0 {
		t.Errorf("after a reset that the function was asked for the BAR is %#x and the mask of its errors %#x", bar, mask)
	}
	k.want(0, cmdRegionWrite, access(0x10, RegionConfig, 4, ones...))
	k.want(syscall.ENOTTY, cmdDeviceFeature, feature(featureGet|featureMigration))
	k.want(0, cmdDeviceReset, nil)
	if got := le.Uint32(read(0x10, RegionConfig, 4)); got != 4 {
		t.Errorf("after a reset the BAR is %#x", got)
	}
}
