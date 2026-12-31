// SPDX-License-Identifier: BSD-3-Clause

package vfiouser

import (
	"errors"
	"fmt"
	"syscall"
)

const (
	featureMigration = 1
	featureState     = 2
	featureSize      = 9

	featureMask = 0xffff
	featureGet  = 1 << 16
	featureSet  = 1 << 17
	featureAsk  = 1 << 18
)

const (
	stateError    = 0
	stateStop     = 1
	stateRunning  = 2
	stateStopCopy = 3
	stateResuming = 4
	stateP2P      = 5 // The device must not access any memory, not even that of another device.
)

// depth is the distance of each state from running, in steps. Stop-copy and resuming have the same depth, and a move from one to
// the other goes through stop.
var depth = map[uint32]int{stateRunning: 0, stateP2P: 1, stateStop: 2, stateStopCopy: 3, stateResuming: 3}

var line = []uint32{stateRunning, stateP2P, stateStop}

var (
	errState    = errors.New("vfiouser: no such state")
	errTooLarge = errors.New("vfiouser: a saved function that could not be loaded again")
)

func (s *session) feature(b []byte) ([]byte, syscall.Errno) {
	if len(b) < 8 {
		return nil, syscall.EINVAL
	}
	if s.function.migrator == nil {
		return nil, syscall.ENOTTY
	}
	flags := le.Uint32(b[4:])
	kind, does := flags&featureMask, uint32(featureGet)
	switch kind {
	case featureMigration, featureSize:
	case featureState:
		does |= featureSet
	default:
		return nil, syscall.ENOTTY
	}
	asked := flags & (featureGet | featureSet)
	if asked&^does != 0 {
		return nil, syscall.EINVAL
	}
	if flags&featureAsk != 0 {
		return b, 0
	}
	if asked != featureGet && asked != featureSet {
		return nil, syscall.EINVAL
	}
	head := pack(16, flags)
	switch kind {
	case featureMigration:
		const stopCopy, p2p = 1, 2
		return le.AppendUint64(head, stopCopy|p2p), 0
	case featureSize: // Without an answer, a client assumes 100 GB for each function.
		return le.AppendUint64(head, s.function.stateSize()), 0
	}
	if asked == featureSet {
		if len(b) < 16 {
			return nil, syscall.EINVAL
		}
		from := s.state
		if err := s.move(le.Uint32(b[8:])); err != nil {
			s.log.Error("migration state", "from", from, "to", le.Uint32(b[8:]), "error", err)
			if errors.Is(err, errState) {
				return nil, syscall.EINVAL
			}
			return nil, syscall.EIO
		}
	}
	const noFD = 0xffffffff // The state is sent in messages. A 0 here would be taken for a file descriptor.
	return append(head, pack(s.state, noFD)...), 0
}

// move goes to a state step by step. A client names only the last state, but the steps on the way have work to do, such as
// loading.
func (s *session) move(to uint32) error {
	end, known := depth[to]
	if _, ok := depth[s.state]; !known || !ok {
		return errState
	}
	for s.state != to {
		next := to
		switch at := depth[s.state]; {
		case at == depth[stateResuming]:
			next = stateStop
		case at < end-1:
			next = line[at+1]
		case at > end+1:
			next = line[at-1]
		}
		if err := s.step(next); err != nil {
			if next != stateStopCopy { // A device that could not be saved is as it was, and may go on.
				s.state = stateError // Only a reset leads out of this state.
			}
			return err
		}
		s.state = next
	}
	return nil
}

func (s *session) step(next uint32) (err error) {
	switch {
	case s.state == stateRunning:
		s.function.Stop()
	case next == stateRunning:
		s.function.Continue()
	case next == stateStopCopy:
		if s.out, err = s.function.Snapshot(); err == nil && len(s.out) > MaxState {
			err = fmt.Errorf("%w: %d bytes, of %d at most", errTooLarge, len(s.out), MaxState)
		}
		if err != nil {
			s.out = nil
		}
	case next == stateResuming:
		s.in = nil
	case s.state == stateStopCopy:
		s.out = nil
	case s.state == stateResuming:
		err = s.function.Restore(s.in)
		s.in = nil
	}
	return err
}

func (s *session) readState(b []byte) ([]byte, syscall.Errno) {
	w, ok := words(b, 2)
	if !ok || s.state != stateStopCopy {
		return nil, syscall.EINVAL
	}
	n := min(int(min(w[1], MaxTransfer)), len(s.out))
	out := append(pack(uint32(8+n), uint32(n)), s.out[:n]...)
	s.out = s.out[n:]
	return out, 0
}

func (s *session) writeState(b []byte) syscall.Errno {
	w, ok := words(b, 2)
	if !ok || s.state != stateResuming || uint64(w[1]) != uint64(len(b)-8) {
		return syscall.EINVAL
	}
	if len(s.in)+len(b)-8 > MaxState {
		return syscall.EFBIG
	}
	s.in = append(s.in, b[8:]...)
	return 0
}
