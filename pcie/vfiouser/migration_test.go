// SPDX-License-Identifier: BSD-3-Clause

package vfiouser

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func feature(flags uint32, words ...uint32) []byte {
	return pack(append([]uint32{16, flags}, words...)...)
}

func (k *client) setState(errno syscall.Errno, to uint32) []byte {
	k.t.Helper()
	return k.want(errno, cmdDeviceFeature, feature(featureState|featureSet, to, 0))
}

func (k *client) state() uint32 {
	k.t.Helper()
	return le.Uint32(k.want(0, cmdDeviceFeature, feature(featureState|featureGet, 0, 0))[8:])
}

func TestMigrationFeatures(t *testing.T) {
	k := start(t).greet()
	t.Run("stop-copy and peer to peer", func(t *testing.T) {
		if got := k.want(0, cmdDeviceFeature, feature(featureMigration|featureGet, 0, 0)); le.Uint64(got[8:]) != 3 {
			t.Error(got)
		}
	})
	t.Run("a new state comes with no descriptor", func(t *testing.T) {
		if got := k.setState(0, stateStop); !bytes.Equal(got, feature(featureState|featureSet, stateStop, 1<<32-1)) {
			t.Error(got)
		}
	})
	t.Run("size", func(t *testing.T) {
		got := k.want(0, cmdDeviceFeature, feature(featureSize|featureGet, 0, 0))
		if le.Uint64(got[8:]) != uint64(12345+sumSize+partSize) {
			t.Error(got)
		}
	})
	t.Run("asked for", func(t *testing.T) {
		k.want(0, cmdDeviceFeature, feature(featureState|featureSet|featureGet|featureAsk))
		k.want(syscall.EINVAL, cmdDeviceFeature, feature(featureMigration|featureSet|featureAsk))
		k.want(syscall.ENOTTY, cmdDeviceFeature, feature(6|featureGet|featureAsk)) // the log of written memory
	})
	t.Run("cut short", func(t *testing.T) {
		k.want(syscall.EINVAL, cmdDeviceFeature, pack(8))
		k.want(syscall.EINVAL, cmdDeviceFeature, feature(featureState|featureSet, stateStop))
	})
}

func TestMigrationSteps(t *testing.T) {
	of := (&fake{bar: make([]byte, 4096)}).function()
	of.Stop()
	state, err := of.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		to   []uint32
		want string
	}{
		{"saving in one jump", []uint32{stateStopCopy}, "quiesce save"},
		{"step by step", []uint32{stateP2P, stateStop, stateStopCopy, stateStop, stateP2P, stateRunning}, "quiesce save resume"},
		{"back in one jump", []uint32{stateStopCopy, stateRunning}, "quiesce save resume"},
		{"loading in one jump", []uint32{stateResuming, stateRunning}, "quiesce load resume"},
		{"loading, then peer to peer", []uint32{stateResuming, stateP2P}, "quiesce load"},
		{"from loading to saving", []uint32{stateResuming, stateStopCopy}, "quiesce load save"},
		{"from saving to loading", []uint32{stateStopCopy, stateResuming}, "quiesce save"},
	} {
		t.Run(c.name, func(t *testing.T) {
			k := start(t).greet()
			for _, to := range c.to {
				if k.setState(0, to); to == stateResuming {
					k.want(0, cmdMigrationWrite, append(pack(uint32(8+len(state)), uint32(len(state))), state...))
				}
			}
			if got := strings.TrimPrefix(k.dev.history(), anew+" "); got != c.want {
				t.Errorf("%q, want %q", got, c.want)
			}
			if got := k.state(); got != c.to[len(c.to)-1] {
				t.Error("state", got)
			}
		})
	}
	t.Run("no such state", func(t *testing.T) { start(t).greet().setState(syscall.EINVAL, 6) })
	t.Run("a state that does not load", func(t *testing.T) {
		k := start(t).greet()
		unlock := k.dev.hold()
		k.dev.loadFail = true
		unlock()
		k.setState(0, stateResuming)
		k.setState(syscall.EIO, stateRunning)
		k.setState(syscall.EINVAL, stateRunning)
		if strings.Contains(strings.TrimPrefix(k.dev.history(), anew), "resume") {
			t.Error("it runs on")
		}
	})
}

// A snapshot that fails must not cost the machine its device.
func TestADeviceThatCannotBeSavedGoesOn(t *testing.T) {
	k := start(t).greet()
	unlock := k.dev.hold()
	k.dev.saveFail = true
	unlock()
	k.setState(syscall.EIO, stateStopCopy)
	if got := k.state(); got != stateStop {
		t.Errorf("it is in the state %d, want %d", got, stateStop)
	}
	k.setState(0, stateRunning)
	if got, want := k.dev.history(), anew+" quiesce save resume"; got != want {
		t.Errorf("the device had %q, want %q", got, want)
	}
}

func TestAFailedStepIsLogged(t *testing.T) {
	var said bytes.Buffer
	dev := &fake{loadFail: true}
	s := &session{state: stateResuming, function: dev.function(), log: slog.New(slog.NewTextHandler(&said, nil))}
	if _, errno := s.feature(feature(featureState|featureSet, stateStop, 0)); errno != syscall.EIO {
		t.Error(errno)
	}
	if !strings.Contains(said.String(), "from=4 to=1 ") {
		t.Errorf("the log has %s", &said)
	}
}

// TestMigrationSeesEveryWrite has writes posted right before the stop: all of them are to be in the state.
func TestMigrationSeesEveryWrite(t *testing.T) {
	k := start(t).greet()
	for i := range 200 {
		k.post(cmdRegionWrite, flagNoReply, access(uint64(i), 0, 1, byte(i)))
	}
	k.setState(0, stateStopCopy)
	var state []byte
	for {
		got := k.want(0, cmdMigrationRead, pack(8, 1000))
		if n := le.Uint32(got[4:]); int(n) != len(got)-8 || le.Uint32(got) != 8+n {
			t.Fatal(got[:8])
		} else if n == 0 {
			break
		}
		state = append(state, got[8:]...)
	}
	bar := state[sumSize+partSize:]
	if len(bar) != 4096 || bar[199] != 199 {
		t.Fatal(len(bar))
	}
	k.want(0, cmdDeviceReset, nil)
	unlock := k.dev.hold()
	clear(k.dev.bar)
	unlock()
	k.want(syscall.EINVAL, cmdMigrationWrite, pack(9, 1)) // not in its state, nor of its size
	k.setState(0, stateResuming)
	k.want(syscall.EINVAL, cmdMigrationWrite, pack(9, 2, 1))
	k.want(syscall.EINVAL, cmdMigrationRead, pack(8, 1))
	for part := range slices.Chunk(state, 1500) {
		k.want(0, cmdMigrationWrite, append(pack(uint32(8+len(part)), uint32(len(part))), part...))
	}
	k.setState(0, stateRunning)
	defer k.dev.hold()()
	if !bytes.Equal(k.dev.bar, bar) {
		t.Error("another state came back")
	}
}

func TestMigrationStateIsBounded(t *testing.T) {
	s := &session{state: stateResuming, in: make([]byte, MaxState-1)}
	if errno := s.writeState(append(pack(9, 1), 0)); errno != 0 {
		t.Error(errno)
	}
	if errno := s.writeState(append(pack(9, 1), 0)); errno != syscall.EFBIG {
		t.Error(errno)
	}
}

// A state that could not be loaded is refused while the machine that it is of can still go on.
func TestStateThatIsTooLarge(t *testing.T) {
	most := MaxState - sumSize - partSize
	room := make([]byte, most+1)
	for size, fails := range map[int]bool{most: false, most + 1: true} {
		dev := &fake{saves: room[:size]}
		s := &session{state: stateRunning, function: dev.function()}
		if err := s.move(stateStop); err != nil {
			t.Fatal(err)
		}
		if err := s.move(stateStopCopy); (err != nil) != fails || (s.state == stateStop) != fails || (s.out == nil) != fails {
			t.Errorf("%d bytes: %v, state %d, %d bytes kept", size, err, s.state, len(s.out))
		}
	}
}

func TestStateGoesInParts(t *testing.T) {
	s := &session{state: stateStopCopy, out: make([]byte, MaxTransfer+9)}
	for _, want := range []int{MaxTransfer, 9, 0} {
		if b, errno := s.readState(pack(8, MaxTransfer+9)); errno != 0 || len(b) != 8+want {
			t.Errorf("%d bytes, want %d: %v", len(b)-8, want, errno)
		}
	}
}
