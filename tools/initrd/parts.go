// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"

	"github.com/sineferro/libhootl/encoding/cpio"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

// The compressions that this program reads and writes.
const trailer = "TRAILER!!!" // the name of the entry that ends an archive

const (
	none     = "none"
	withGzip = "gzip"
	withZstd = "zstd"
	withXZ   = "xz"
)

// magics has how each compression that a kernel may read begins.
var magics = []struct{ name, begins string }{
	{withGzip, "\x1f\x8b"}, {withZstd, "\x28\xb5\x2f\xfd"}, {withXZ, "\xfd7zXZ\x00"},
	{"bzip2", "BZh"}, {"lzma", "\x5d\x00\x00"}, {"lzo", "\x89LZO"}, {"lz4", "\x02\x21\x4c\x18"},
}

// part is a piece of an image that is compressed by itself, or not at all. A kernel unpacks one after the other, and each
// may have several archives.
type part struct {
	At          int64  `json:"at"`
	Size        int64  `json:"size"`
	Compression string `json:"compression"`
	Check       string `json:"check,omitempty"` // of xz and zstd: a kernel that is built without that of xz refuses the part
	end         int64  // where the end of its last archive begins, in what comes out of it
}

// place is where an entry is in what comes out of a part, with its padding.
type place struct {
	part     int
	archive  int // within the part
	from, to int64
}

// checks are the ways in which xz can tell that something is damaged, by the number in the header of a stream.
var checks = map[byte]string{0: none, 1: "crc32", 4: "crc64", 10: "sha256"}

// readers has what reads a compression. It is given where the part begins and the size of the image, and returns also how many
// bytes the part has, once it is read.
var readers = map[string]func(r io.ReaderAt, at, size int64) (io.Reader, func() int64, error){
	withGzip: openGzip, withXZ: openXZ, withZstd: openZstd,
}

// counted counts what is read of it.
type counted struct {
	*bufio.Reader
	n int64
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.Reader.Read(b)
	c.n += int64(n)
	return n, err
}

func (c *counted) ReadByte() (byte, error) {
	b, err := c.Reader.ReadByte()
	if err == nil {
		c.n++
	}
	return b, err
}

func count(r io.Reader) *counted { return &counted{Reader: bufio.NewReaderSize(r, 1<<16)} }

type visitor func(at place, e *cpio.Entry, data io.Reader) error

// walk calls visit for each entry of an image, with the number of its part. Like a kernel, it takes zero bytes between two
// archives, and nothing else.
func walk(r io.ReaderAt, size int64, visit visitor) (parts []part, err error) {
	for at := int64(0); at < size; {
		plain := count(io.NewSectionReader(r, at, size-at))
		found, end, err := archives(plain, at, len(parts), visit)
		if err != nil {
			return nil, err
		}
		if found {
			parts = append(parts, part{At: at, Size: plain.n, Compression: none, end: end})
		}
		if at += plain.n; at == size {
			break
		}
		begins, _ := plain.Peek(6)
		compression := ""
		for _, m := range magics {
			if bytes.HasPrefix(begins, []byte(m.begins)) {
				compression = m.name
			}
		}
		open := readers[compression]
		if open == nil && compression != "" {
			return nil, fmt.Errorf("the part at %d is compressed with %s, which this program does not read", at, compression)
		} else if open == nil {
			return nil, fmt.Errorf("at %d there is neither an archive nor something compressed", at)
		}
		wrong := func(err error) error {
			return fmt.Errorf("the part at %d, compressed with %s: %w", at, compression, err)
		}
		unpacked, used, err := open(r, at, size)
		if err != nil {
			return nil, wrong(err)
		}
		within := count(&limited{unpacked, tool.MaxUnpacked})
		found, end, err = archives(within, 0, len(parts), visit)
		if err != nil {
			return nil, wrong(err)
		}
		if _, err := within.Peek(1); err == nil || !found {
			return nil, wrong(errors.New("there is something else than archives in it"))
		} else if !errors.Is(err, io.EOF) {
			return nil, wrong(err)
		}
		one := part{At: at, Size: used(), Compression: compression, end: end}
		if compression == withXZ {
			var b [1]byte
			if _, err := r.ReadAt(b[:], at+7); err != nil {
				return nil, wrong(err)
			}
			one.Check = checks[b[0]]
		}
		if compression == withZstd {
			if one.Check = "xxh64"; !summed(r, at) {
				one.Check = none
			}
		}
		parts = append(parts, one)
		at += used()
	}
	if len(parts) == 0 {
		return nil, errors.New("there is no archive in it")
	}
	return parts, nil
}

// limited fails if there is more than a limit, and does not end as if that were all.
type limited struct {
	r    io.Reader
	left int64
}

func (l *limited) Read(b []byte) (int, error) {
	n, err := l.r.Read(b)
	if l.left -= int64(n); l.left < 0 {
		return 0, fmt.Errorf("more than %d bytes come out of it", int64(tool.MaxUnpacked))
	}
	return n, err
}

// headerSize is the size of what is before the data of an entry.
func headerSize(name string) int64 { return (110 + int64(len(name)) + 1 + 3) &^ 3 }

// archives reads the archives at the beginning of r, which is at that place of what a kernel counts from. It stops before
// anything else than an archive or zero bytes, and says where the end of the last archive begins.
func archives(r *counted, at int64, part int, visit visitor) (found bool, end int64, err error) {
	for n := -1; ; {
		b, err := r.Peek(1)
		if errors.Is(err, io.EOF) {
			return found, end, nil
		}
		if err != nil {
			return found, end, err
		}
		if b[0] == 0 {
			_, _ = r.ReadByte()
			continue
		}
		if b[0] != '0' {
			return found, end, nil
		}
		if (at+r.n)%4 != 0 {
			return found, end, fmt.Errorf("the archive at %d is not at a multiple of 4, so no kernel reads it", at+r.n)
		}
		found = true
		n++
		for a := cpio.NewReader(r); ; {
			e, err := a.Next()
			if errors.Is(err, io.EOF) {
				end = r.n - headerSize(trailer)
				break
			}
			if err != nil {
				return found, end, err
			}
			from := r.n - headerSize(e.Name)
			if err := visit(place{part, n, from, r.n + (e.Size+3)&^3}, e, a); err != nil {
				return found, end, err
			}
		}
	}
}

func openGzip(r io.ReaderAt, at, size int64) (io.Reader, func() int64, error) {
	from := count(io.NewSectionReader(r, at, size-at))
	z, err := gzip.NewReader(from)
	if err != nil {
		return nil, nil, err
	}
	z.Multistream(false) // what follows is a part of its own
	return z, func() int64 { return from.n }, nil
}

// xzStream reads one stream. The library says of what follows it only that it is not expected, after it has read a byte of that.
type xzStream struct {
	*xz.Reader
	r    io.ReaderAt
	at   int64
	from *counted
	over int64
}

func openXZ(r io.ReaderAt, at, size int64) (io.Reader, func() int64, error) {
	from := count(io.NewSectionReader(r, at, size-at))
	z, err := xz.ReaderConfig{SingleStream: true}.NewReader(from)
	if err != nil {
		return nil, nil, err
	}
	s := &xzStream{Reader: z, r: r, at: at, from: from}
	return s, func() int64 { return from.n - s.over }, nil
}

func (s *xzStream) Read(b []byte) (int, error) {
	if s.over > 0 {
		return 0, io.EOF
	}
	n, err := s.Reader.Read(b)
	if err != nil && !errors.Is(err, io.EOF) {
		// The last bytes of a stream are the checksum of the six behind it, those six, and "YZ".
		var foot [12]byte
		if _, e := s.r.ReadAt(foot[:], s.at+s.from.n-1-int64(len(foot))); e == nil && string(foot[10:]) == "YZ" &&
			binary.LittleEndian.Uint32(foot[:]) == crc32.ChecksumIEEE(foot[4:10]) {
			s.over = 1
			return n, io.EOF
		}
	}
	return n, err
}

// openZstd finds the end of the frames first, as the library goes on into what is behind them.
func openZstd(r io.ReaderAt, at, size int64) (io.Reader, func() int64, error) {
	n, err := frames(io.NewSectionReader(r, at, size-at))
	if err != nil {
		return nil, nil, err
	}
	z, err := zstd.NewReader(io.NewSectionReader(r, at, n), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(128<<20))
	return z, func() int64 { return n }, err
}

// frames returns the size of the frames that r begins with. A frame is a header and blocks, each with its size before it.
func frames(r *io.SectionReader) (at int64, err error) {
	for {
		head := make([]byte, zstd.HeaderMaxSize)
		n, err := r.ReadAt(head, at)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		if head = head[:n]; at > 0 && !bytes.HasPrefix(head, []byte(magics[1].begins)) {
			return at, nil
		}
		var h zstd.Header
		if err := h.Decode(head); err != nil {
			return 0, err
		}
		at += int64(h.HeaderSize)
		for last := false; !last; {
			var b [4]byte
			if _, err := r.ReadAt(b[:3], at); err != nil {
				return 0, errors.New("it ends too early")
			}
			block := binary.LittleEndian.Uint32(b[:])
			last = block&1 == 1
			at += 3
			if kind := block >> 1 & 3; kind == 1 { // one byte that is repeated
				at++
			} else {
				at += int64(block >> 3)
			}
		}
		if h.HasCheckSum {
			at += 4
		}
		if at > r.Size() {
			return 0, errors.New("it ends too early")
		}
	}
}

// summed tells whether the first frame at a place says that it has a checksum.
func summed(r io.ReaderAt, at int64) bool {
	var b [5]byte
	_, err := r.ReadAt(b[:], at)
	return err == nil && b[4]&4 != 0
}

// compress returns a writer whose Close ends the compression. The same input gives the same bytes.
func compress(w io.Writer, compression string) (io.WriteCloser, error) {
	switch compression {
	case withGzip:
		return gzip.NewWriterLevel(w, gzip.BestCompression)
	case withZstd:
		return zstd.NewWriter(w, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedBetterCompression))
	case withXZ:
		// The kernel knows no larger checksum than this one.
		return xz.WriterConfig{CheckSum: xz.CRC32}.NewWriter(w)
	default:
		return plain{w}, nil
	}
}

type plain struct{ io.Writer }

func (plain) Close() error { return nil }
