// SPDX-License-Identifier: BSD-3-Clause

package vfiouser

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func memory(t *testing.T, size int) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "memory"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := f.Truncate(int64(size)); err != nil {
		t.Fatal(err)
	}
	return f
}

func dma(address, size, offset uint64, flags uint32) []byte {
	b := le.AppendUint64(pack(32, flags), offset)
	return le.AppendUint64(le.AppendUint64(b, address), size)
}

func unmap(address, size uint64, flags uint32) []byte {
	return le.AppendUint64(le.AppendUint64(pack(24, flags), address), size)
}

func TestMemory(t *testing.T) {
	k := start(t).greet()
	f := memory(t, 3*4096)
	fd := int(f.Fd())
	k.want(0, cmdDMAMap, dma(0x10000, 4096, 4096, 3), fd)
	k.want(0, cmdDMAMap, dma(0x11000, 4096, 0, 1), fd) // the next page lies elsewhere in the file, read only
	k.want(0, cmdDMAMap, dma(0x20000, 4096, 0, 3))     // no descriptor
	h := k.dev.machine()
	if err := h.WriteMemory(0x10ffe, []byte{8, 9}); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 2)
	if _, err := f.ReadAt(b, 8190); err != nil || !bytes.Equal(b, []byte{8, 9}) {
		t.Fatal(b, err)
	}
	if _, err := f.WriteAt([]byte{5, 6}, 0); err != nil {
		t.Fatal(err)
	}
	b = make([]byte, 4)
	if err := h.ReadMemory(0x10ffe, b); err != nil || !bytes.Equal(b, []byte{8, 9, 5, 6}) {
		t.Fatal(b, err)
	}
	for name, err := range map[string]error{
		"across into read only": h.WriteMemory(0x10ffe, b),
		"without a descriptor":  h.ReadMemory(0x20000, b),
		"past the end":          h.ReadMemory(0x11fff, b),
		"nowhere":               h.ReadMemory(0, b),
		"address that wraps":    h.ReadMemory(1<<64-2, b),
	} {
		if !errors.Is(err, ErrNotMapped) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if b := make([]byte, 2); h.ReadMemory(0x10ffe, b) != nil || !bytes.Equal(b, []byte{8, 9}) {
		t.Error("a refused write changed memory")
	}
	k.want(syscall.EEXIST, cmdDMAMap, dma(0x10800, 4096, 0, 3), fd)
	k.want(syscall.EINVAL, cmdDMAMap, dma(0x30000, 4*4096, 0, 3), fd) // more than the file has
	k.want(syscall.EINVAL, cmdDMAMap, dma(0x30000, 0, 0, 3), fd)
	k.want(syscall.EINVAL, cmdDMAMap, dma(1<<64-4096, 8192, 0, 3), fd)
	k.want(syscall.EINVAL, cmdDMAMap, dma(0x30000, 4096, 0, 3)[:31], fd)
	k.want(syscall.EINVAL, cmdDMAMap, dma(0x30000, 4096, 0, 3), fd, fd)
	k.want(syscall.EINVAL, cmdDMAMap, dma(0x30000, 4096, 0, 2), fd) // to be written only

	for _, cut := range [][]byte{
		unmap(0x10000, 2048, 0), unmap(0x10800, 2048, 0), unmap(0x10800, 1024, 0), unmap(0x10000, 0x1800, 0),
	} {
		if _, errno := k.call(cmdDMAUnmap, cut); errno != syscall.EINVAL || h.ReadMemory(0x10ffe, b) != nil {
			t.Errorf("a piece is cut in two by % x: %v, %v", cut[8:], errno, h.ReadMemory(0x10ffe, b))
		}
	}
	k.want(0, cmdDMAUnmap, unmap(0x50000, 4096, 0)) // where nothing is
	k.want(0, cmdDMAUnmap, unmap(0x10000, 4096, 0))
	if err := h.ReadMemory(0x10000, b); !errors.Is(err, ErrNotMapped) {
		t.Error("still mapped", err)
	}
	if err := h.ReadMemory(0x11000, b); err != nil {
		t.Error("the neighbour went too", err)
	}
	k.want(0, cmdDMAUnmap, unmap(0, 0, 2))
	if err := h.ReadMemory(0x11000, b); !errors.Is(err, ErrNotMapped) {
		t.Error("unmap all left one", err)
	}
	k.want(syscall.EINVAL, cmdDMAUnmap, unmap(0, 0, 0)[:23])
}

// A page may be gone although it is mapped: its file has shrunk, or what the memory is made of has run out.
func TestMemoryThatIsGone(t *testing.T) {
	k, f := start(t).greet(), memory(t, 2*4096)
	k.want(0, cmdDMAMap, dma(0x10000, 2*4096, 0, 3), int(f.Fd()))
	if err := f.Truncate(4096); err != nil {
		t.Fatal(err)
	}
	h, b := k.dev.machine(), make([]byte, 8)
	if read, write := h.ReadMemory(0x11000, b), h.WriteMemory(0x11000, b); read == nil || write == nil {
		t.Errorf("read: %v, write: %v", read, write)
	}
	if err := errors.Join(h.ReadMemory(0x10000, b), h.WriteMemory(0x10000, b)); err != nil {
		t.Error("the page before it:", err)
	}
}

// The machine's memory is let go when it says so, and at its end, however many machines come one after the other.
func TestMemoryIsLetGo(t *testing.T) {
	k, f := start(t).greet(), memory(t, 2*4096)
	mapped := func() int {
		t.Helper()
		b, err := os.ReadFile("/proc/self/maps")
		if err != nil {
			t.Skip(err)
		}
		return strings.Count(string(b), f.Name())
	}
	k.want(0, cmdDMAMap, dma(0x10000, 4096, 0, 1), int(f.Fd()))
	k.want(0, cmdDMAMap, dma(0x20000, 4096, 4096, 3), int(f.Fd()))
	if got := mapped(); got != 2 {
		t.Fatalf("%d maps, want 2", got)
	}
	k.want(0, cmdDMAUnmap, unmap(0x10000, 4096, 0))
	if got := mapped(); got != 1 {
		t.Errorf("%d maps after one was taken back, want 1", got)
	}
	k.c.Close()
	k.dial()
	k.greet() // which is served once the one before is over
	if got := mapped(); got != 0 {
		t.Errorf("%d maps after the machine has gone", got)
	}
}

func TestMemoryIsCounted(t *testing.T) {
	k := start(t).greet()
	for i := range uint64(maxMaps) {
		k.want(0, cmdDMAMap, dma(i<<12, 4096, 0, 3))
	}
	k.want(syscall.ENOSPC, cmdDMAMap, dma(maxMaps<<12, 4096, 0, 3))
}

func irq(flags, index, start, count uint32) []byte { return pack(20, flags, index, start, count) }

func TestInterrupts(t *testing.T) {
	k := start(t).greet()
	const byFD, off = 4 | 32, 1 | 32
	pipes := make([][2]int, 2)
	for i := range pipes {
		if err := syscall.Pipe(pipes[i][:]); err != nil {
			t.Fatal(err)
		}
		defer syscall.Close(pipes[i][0])
	}
	k.want(0, cmdSetIRQs, irq(byFD, 2, 1, 2), pipes[0][1], pipes[1][1])
	syscall.Close(pipes[0][1])
	syscall.Close(pipes[1][1])
	k.dev.machine().Interrupt(2)
	k.dev.machine().Interrupt(3) // not enabled
	b := make([]byte, 16)
	if n, err := syscall.Read(pipes[1][0], b); n != 8 || err != nil || b[0] != 1 {
		t.Fatal(n, err, b)
	}
	const mask = 1 | 8
	k.want(0, cmdSetIRQs, irq(mask, 2, 0, 0)) // which takes no vector away
	k.dev.machine().Interrupt(2)
	if err := syscall.SetNonblock(pipes[1][0], true); err != nil {
		t.Fatal(err)
	}
	if n, err := syscall.Read(pipes[1][0], b); n != 8 || err != nil {
		t.Fatal("after a mask:", n, err)
	}
	// Once the server lets go of the last writer, the reader sees the end.
	k.want(0, cmdSetIRQs, irq(byFD, 2, 1, 1))
	if n, err := syscall.Read(pipes[0][0], b); n != 0 || err != nil {
		t.Error("vector 1 is still held", n, err)
	}
	k.want(0, cmdSetIRQs, irq(off, 2, 0, 0))
	if n, err := syscall.Read(pipes[1][0], b); n != 0 || err != nil {
		t.Error("vector 2 is still held", n, err)
	}
	k.want(0, cmdSetIRQs, irq(off, 0, 0, 0))
	k.want(syscall.EINVAL, cmdSetIRQs, irq(byFD, 2, 3, 2))
	k.want(syscall.EINVAL, cmdSetIRQs, irq(byFD, 2, 1<<32-1, 2))
	k.want(syscall.EINVAL, cmdSetIRQs, irq(byFD, 5, 0, 1))
	k.want(syscall.EINVAL, cmdSetIRQs, irq(byFD, 2, 0, 1)[:19])
}
