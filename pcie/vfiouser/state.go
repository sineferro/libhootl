// SPDX-License-Identifier: BSD-3-Clause

package vfiouser

import (
	"encoding/binary"
	"errors"
	"hash/crc32"

	"github.com/sineferro/libhootl/pcie/configspace"
)

// partVersion is the version of part. It must change with the form of part, and also with the place or the meaning of a register
// in the configuration space.
const partVersion = 1

// part is what a Function saves of itself. A saved state is a checksum of all that follows, the part, and then the state of the
// device.
type part struct {
	Version      uint32
	Device       uint32 // the version of the device's state
	Off          bool
	Speed, Width int32
	Space        [configspace.Size]byte
}

const sumSize = 4

var (
	partSize   = binary.Size(part{})
	castagnoli = crc32.MakeTable(crc32.Castagnoli)

	errNoMigrator = errors.New("vfiouser: a device that cannot be saved or loaded")
	errDamaged    = errors.New("vfiouser: a saved function that is damaged")
	errPart       = errors.New("vfiouser: a saved function of another version")
)

func (f *Function) save() part {
	s := f.space.Save()
	return part{partVersion, f.migrator.StateVersion(), f.off.Load(), int32(s.Speed), int32(s.Width), s.Bytes}
}

func (p *part) space() configspace.State {
	return configspace.State{Bytes: p.Space, Speed: int(p.Speed), Width: int(p.Width)}
}

// Snapshot returns the state of the function and of its device. The device must be a Migrator, and Stop must have been called.
func (f *Function) Snapshot() ([]byte, error) {
	if f.migrator == nil {
		return nil, errNoMigrator
	}
	f.migrator.Lock()
	defer f.migrator.Unlock()
	own := f.save()
	state, err := f.migrator.Save()
	if err != nil {
		return nil, err
	}
	b := make([]byte, sumSize, sumSize+partSize+len(state))
	if b, err = binary.Append(b, le, own); err != nil {
		return nil, err
	}
	b = append(b, state...)
	le.PutUint32(b, crc32.Checksum(b[sumSize:], castagnoli))
	return b, nil
}

// Restore replaces the state of the function and of its device with one that Snapshot returned. The device must be a Migrator,
// and Stop must have been called.
//
// Restore returns an error if the state is damaged or of another version, or if its link is one that SetLink does not take for
// the description. In these cases nothing has changed, and the device was not asked. Restore also returns the error of the
// device's Load.
func (f *Function) Restore(b []byte) error {
	if f.migrator == nil {
		return errNoMigrator
	}
	if len(b) < sumSize || le.Uint32(b) != crc32.Checksum(b[sumSize:], castagnoli) {
		return errDamaged
	}
	var own part
	n, err := binary.Decode(b[sumSize:], le, &own)
	if err != nil {
		return errDamaged
	}
	if own.Version != partVersion || own.Device != f.migrator.StateVersion() {
		return errPart
	}
	f.migrator.Lock()
	defer f.migrator.Unlock()
	if err := f.space.Check(own.space()); err != nil {
		return err
	}
	if err := f.migrator.Load(b[sumSize+n:]); err != nil {
		return err
	}
	if err := f.space.Load(own.space()); err != nil { // after the device, whose Load may have called Describe
		return err
	}
	f.off.Store(own.Off)
	f.tell()
	return nil
}

// stateSize returns how many bytes Snapshot returns at most, as an estimate.
func (f *Function) stateSize() uint64 { return uint64(sumSize+partSize) + f.migrator.StateSize() }
