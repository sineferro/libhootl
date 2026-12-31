// SPDX-License-Identifier: BSD-3-Clause

package vfiouser

import (
	"cmp"
	"errors"
	"runtime/debug"
	"slices"
	"sync"
	"syscall"
)

// ErrNotMapped is returned for an address at which the machine shares no memory, or shares it only for reading.
var ErrNotMapped = errors.New("vfiouser: not in the machine's shared memory")

var errGone = errors.New("vfiouser: a page of the machine's memory cannot be had")

type mapping struct {
	address, size uint64
	memory        []byte // nil if the client sent no descriptor
	writable      bool
}

// Host is the machine as a device sees it: its memory and its interrupts. All methods may be called from any goroutine.
type Host struct {
	mu      sync.RWMutex
	maps    []mapping // sorted by address, without overlaps
	vectors map[uint32]int
}

// ReadMemory copies from the machine's memory into p.
func (h *Host) ReadMemory(address uint64, p []byte) error {
	return h.copyMemory(address, uint64(len(p)), false, func(m []byte) { p = p[copy(p, m):] })
}

// WriteMemory copies p into the machine's memory.
func (h *Host) WriteMemory(address uint64, p []byte) error {
	return h.copyMemory(address, uint64(len(p)), true, func(m []byte) { p = p[copy(m, p):] })
}

func (h *Host) copyMemory(address, size uint64, write bool, each func([]byte)) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var room [4][]byte // enough for most accesses, without an allocation
	parts := room[:0]
	for size > 0 {
		i := h.at(address)
		if i < 0 || h.maps[i].memory == nil || write && !h.maps[i].writable {
			return ErrNotMapped
		}
		m := h.maps[i]
		part := m.memory[address-m.address:][:min(size, m.address+m.size-address)]
		parts = append(parts, part)
		address, size = address+uint64(len(part)), size-uint64(len(part))
	}
	return touch(parts, each)
}

// touch calls each for every part, and returns an error if a page of the machine's memory is gone. That happens when the file
// behind the memory has shrunk, or when the host has run out of memory for it. Without touch, Go would end the whole process.
func touch(parts [][]byte, each func([]byte)) (err error) {
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
	defer func() {
		if r := recover(); r != nil {
			if _, fault := r.(interface{ Addr() uintptr }); !fault {
				panic(r)
			}
			err = errGone
		}
	}()
	for _, part := range parts {
		each(part)
	}
	return nil
}

func (h *Host) at(address uint64) int {
	return slices.IndexFunc(h.maps, func(m mapping) bool { return address >= m.address && address-m.address < m.size })
}

// Interrupt raises an MSI-X vector. It does nothing if the machine has not enabled the vector.
func (h *Host) Interrupt(vector uint32) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if fd, ok := h.vectors[vector]; ok {
		_, _ = syscall.Write(fd, []byte{1, 0, 0, 0, 0, 0, 0, 0})
	}
}

func (h *Host) mapMemory(m *message) syscall.Errno {
	if len(m.body) < 32 || len(m.fds) > 1 {
		return syscall.EINVAL
	}
	const readable, writable = 1, 2
	flags, offset := le.Uint32(m.body[4:]), le.Uint64(m.body[8:])
	n := mapping{address: le.Uint64(m.body[16:]), size: le.Uint64(m.body[24:]), writable: flags&writable != 0}
	if n.size == 0 || n.size >= 1<<47 || n.address+n.size < n.address || offset >= 1<<62 || flags&readable == 0 {
		return syscall.EINVAL
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.maps) >= maxMaps {
		return syscall.ENOSPC
	}
	if slices.ContainsFunc(h.maps, func(o mapping) bool { return n.address < o.address+o.size && o.address < n.address+n.size }) {
		return syscall.EEXIST
	}
	if len(m.fds) == 1 {
		var file syscall.Stat_t
		if err := syscall.Fstat(m.fds[0], &file); err != nil || offset+n.size > uint64(max(file.Size, 0)) {
			return syscall.EINVAL // Reading past the end of the file would crash this process.
		}
		protection := syscall.PROT_READ
		if n.writable {
			protection |= syscall.PROT_WRITE
		}
		memory, err := syscall.Mmap(m.fds[0], int64(offset), int(n.size), protection, syscall.MAP_SHARED)
		if err != nil {
			return syscall.EINVAL
		}
		n.memory = memory
	}
	h.maps = append(h.maps, n)
	slices.SortFunc(h.maps, func(a, b mapping) int { return cmp.Compare(a.address, b.address) })
	return 0
}

func (h *Host) unmapMemory(b []byte) ([]byte, syscall.Errno) {
	const all = 2
	if len(b) < 24 {
		return nil, syscall.EINVAL
	}
	address, size := le.Uint64(b[8:]), le.Uint64(b[16:])
	begins := func(m mapping) bool { return m.address >= address && m.address-address < size }
	inside := func(m mapping) bool {
		return le.Uint32(b[4:])&all != 0 || begins(m) && m.size <= size-(m.address-address)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if slices.ContainsFunc(h.maps, func(m mapping) bool { return !inside(m) && (begins(m) || address-m.address < m.size) }) {
		return nil, syscall.EINVAL // This would cut a mapping in two.
	}
	h.maps = slices.DeleteFunc(h.maps, func(m mapping) bool {
		if !inside(m) {
			return false
		}
		m.release()
		return true
	})
	return b[:24], 0
}

func (m mapping) release() {
	if m.memory != nil {
		_ = syscall.Munmap(m.memory)
	}
}

func (h *Host) setVectors(m *message, vectors uint32) syscall.Errno {
	const eventFD, trigger = 1 << 2, 1 << 5
	w, ok := words(m.body, 5)
	if !ok || w[2] >= irqCount {
		return syscall.EINVAL
	}
	flags, start, count := w[1], w[3], w[4]
	if w[2] != irqMSIX {
		if len(m.fds) > 0 {
			return syscall.EINVAL
		}
		return 0 // The function has no such interrupts, so it is no error to turn them off.
	}
	if start > vectors || count > vectors-start || len(m.fds) > int(count) {
		return syscall.EINVAL
	}
	if flags&trigger == 0 {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case count == 0:
		h.clearVectors()
	case flags&eventFD != 0:
		for i := range count {
			vector := start + i
			if old, ok := h.vectors[vector]; ok {
				syscall.Close(old)
				delete(h.vectors, vector)
			}
			if int(i) < len(m.fds) {
				h.vectors[vector] = m.fds[i]
			}
		}
		m.fds = nil
	}
	return 0
}

func (h *Host) clearVectors() {
	for vector, fd := range h.vectors {
		syscall.Close(fd)
		delete(h.vectors, vector)
	}
}

func (h *Host) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clearVectors()
	for _, m := range h.maps {
		m.release()
	}
	h.maps = nil
}
