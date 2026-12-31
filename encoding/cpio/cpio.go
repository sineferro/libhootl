// SPDX-License-Identifier: BSD-3-Clause

// Package cpio reads and writes cpio archives in the form newc, which a Linux kernel unpacks as its first root file system.
//
// Nothing is made up and nothing is lost: an entry has every field of its header, so the entries of an archive that this package
// or GNU cpio wrote make the same archive again. The same entries always give the same bytes.
//
// Input may be broken. A reader takes no memory for what a header only says, and an archive that ends too early is an error.
package cpio

import (
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

var (
	// ErrArchive says that the input is no archive of this form, or a damaged one.
	ErrArchive = errors.New("cpio: not a whole archive")
	// ErrEntry says that an entry cannot be written, or that its data has another size than it said.
	ErrEntry = errors.New("cpio: the entry cannot be written")
)

const (
	plain   = "070701"
	summed  = "070702" // with a sum of the bytes of the data
	header  = 6 + 13*8
	trailer = "TRAILER!!!"
	maxName = 4096 // the bytes of a name with its zero byte, as Linux has it for a path
)

// The bits of a mode that say what an entry is.
const (
	TypeMask   = 0o170000
	TypeSocket = 0o140000
	TypeLink   = 0o120000 // the data is where the link leads
	TypeFile   = 0o100000
	TypeBlock  = 0o060000
	TypeDir    = 0o040000
	TypeChar   = 0o020000
	TypePipe   = 0o010000
)

// Device is the two numbers of a device.
type Device struct{ Major, Minor uint32 }

// Entry is a file, a directory or anything else that has a name. Files with more than one name have an entry for each, with the
// same Inode and On, and the data is with the last one.
type Entry struct {
	Name     string
	Inode    uint32
	Mode     uint32 // its type and its permissions
	UID, GID uint32
	Links    uint32 // how many names it has
	MTime    uint32 // in seconds since 1970
	Size     int64  // the bytes of its data, less than 4 GiB
	On       Device // the device that it was on
	Special  Device // the device that it is, if it is one
}

// Writer writes an archive.
type Writer struct {
	w    io.Writer
	at   int64 // where the next byte goes, for the padding
	left int64 // what is missing of the data
	err  error
}

// NewWriter returns a writer for an archive that has before bytes ahead of it. A kernel unpacks several archives one after the
// other, and looks for each at a multiple of four bytes.
func NewWriter(w io.Writer, before int64) *Writer { return &Writer{w: w, at: before} }

func (w *Writer) put(b []byte) error {
	if w.err != nil {
		return w.err
	}
	n, err := w.w.Write(b)
	w.at += int64(n)
	w.err = err
	return err
}

func (w *Writer) pad() error { return w.put(make([]byte, -w.at&3)) }

// Entry begins an entry. If it has a size, Write has to be called with its data before the next one.
func (w *Writer) Entry(e Entry) error {
	if e.Name == trailer {
		return fmt.Errorf("%w: the name is that of the end of an archive", ErrEntry)
	}
	return w.entry(e)
}

func (w *Writer) entry(e Entry) error {
	switch {
	case w.err != nil:
		return w.err
	case w.left > 0:
		return fmt.Errorf("%w: %d bytes of the one before it are missing", ErrEntry, w.left)
	case e.Name == "" || len(e.Name) >= maxName || strings.Contains(e.Name, "\x00"):
		return fmt.Errorf("%w: its name is empty, too long, or has a zero byte", ErrEntry)
	case e.Size < 0 || e.Size > math.MaxUint32:
		return fmt.Errorf("%w: its size does not fit in 32 bits", ErrEntry)
	}
	b := []byte(plain)
	for _, v := range []uint32{e.Inode, e.Mode, e.UID, e.GID, e.Links, e.MTime, uint32(e.Size), e.On.Major, e.On.Minor,
		e.Special.Major, e.Special.Minor, uint32(len(e.Name) + 1), 0} { //nolint:gosec // both are checked
		b = fmt.Appendf(b, "%08X", v)
	}
	if err := w.pad(); err != nil {
		return err
	}
	if err := w.put(append(append(b, e.Name...), 0)); err != nil {
		return err
	}
	w.left = e.Size
	return w.pad()
}

// Write writes data of the entry. More than its size is an error, and then nothing of it is written.
func (w *Writer) Write(b []byte) (int, error) {
	if w.err == nil && int64(len(b)) > w.left {
		return 0, fmt.Errorf("%w: there is more data than its size", ErrEntry)
	}
	before := w.at
	err := w.put(b)
	w.left -= w.at - before
	return int(w.at - before), err
}

// Close writes the end of the archive. It does not close the writer that NewWriter was given.
func (w *Writer) Close() error {
	if err := w.entry(Entry{Name: trailer, Links: 1}); err != nil {
		return err
	}
	return w.pad()
}

// Reader reads an archive.
type Reader struct {
	r       io.Reader
	at      int64
	left    int64 // what is not read of the data
	sum     uint32
	wantSum uint32
	sums    bool
	err     error
}

// NewReader returns a reader for the archive that begins at the next byte of r. It reads no byte behind the archive.
func NewReader(r io.Reader) *Reader { return &Reader{r: r} }

func (r *Reader) fail(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = fmt.Errorf("%w: it ends too early", ErrArchive)
	}
	r.err = err
	return err
}

func (r *Reader) take(n int64) ([]byte, error) {
	b := make([]byte, n)
	k, err := io.ReadFull(r.r, b)
	r.at += int64(k)
	if err != nil {
		return nil, r.fail(err)
	}
	return b, nil
}

func (r *Reader) skipPadding() error {
	_, err := r.take(-r.at & 3)
	return err
}

// Next returns the next entry, whose data Read gives. At the end of the archive it returns io.EOF.
func (r *Reader) Next() (*Entry, error) {
	if r.err != nil {
		return nil, r.err
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		return nil, err
	}
	if err := r.skipPadding(); err != nil {
		return nil, err
	}
	b, err := r.take(header)
	if err != nil {
		return nil, err
	}
	magic := string(b[:6])
	if magic != plain && magic != summed {
		return nil, r.fail(fmt.Errorf("%w: there is no entry where one has to be", ErrArchive))
	}
	var f [13]uint32
	for i := range f {
		digits := string(b[6+8*i:][:8])
		v, err := strconv.ParseUint(digits, 16, 32)
		if err != nil || digits[0] == '+' {
			return nil, r.fail(fmt.Errorf("%w: a header has something that is no number", ErrArchive))
		}
		f[i] = uint32(v)
	}
	if f[11] < 2 || f[11] > maxName {
		return nil, r.fail(fmt.Errorf("%w: a name is empty or longer than %d bytes", ErrArchive, maxName-1))
	}
	name, err := r.take(int64(f[11]))
	if err != nil {
		return nil, err
	}
	e := &Entry{Inode: f[0], Mode: f[1], UID: f[2], GID: f[3], Links: f[4], MTime: f[5], Size: int64(f[6]),
		On: Device{f[7], f[8]}, Special: Device{f[9], f[10]}, Name: string(name[:len(name)-1])}
	if name[len(name)-1] != 0 || strings.Contains(e.Name, "\x00") {
		return nil, r.fail(fmt.Errorf("%w: a name does not end where it has to", ErrArchive))
	}
	if err := r.skipPadding(); err != nil {
		return nil, err
	}
	if e.Name == trailer {
		if e.Size != 0 {
			return nil, r.fail(fmt.Errorf("%w: its end has data", ErrArchive))
		}
		r.err = io.EOF
		return nil, io.EOF
	}
	r.left, r.sum, r.wantSum, r.sums = e.Size, 0, f[12], magic == summed && e.Mode&TypeMask == TypeFile
	return e, nil
}

// Read reads the data of the entry that Next returned last.
func (r *Reader) Read(b []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	if r.left == 0 {
		if r.sums && r.sum != r.wantSum {
			return 0, r.fail(fmt.Errorf("%w: the data of an entry does not have the sum that the header says", ErrArchive))
		}
		return 0, io.EOF
	}
	n, err := r.r.Read(b[:min(int64(len(b)), r.left)])
	r.at += int64(n)
	r.left -= int64(n)
	for _, c := range b[:n] {
		r.sum += uint32(c)
	}
	if err != nil && (r.left > 0 || !errors.Is(err, io.EOF)) {
		return n, r.fail(err)
	}
	return n, nil
}
