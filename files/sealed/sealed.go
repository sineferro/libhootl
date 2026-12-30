// SPDX-License-Identifier: BSD-3-Clause

// Package sealed reads and writes the file in which a program saves its state for a later run. The file is written whole or not
// at all, survives a loss of power, and can be read only by its owner.
//
// The first line of a file has the name of the program, the kind of state, the version of its form, and the SHA-256 of the rest.
// The state follows. The program encodes it as it likes.
//
//	lamp Snapshot 1 4b5a...
//
// The digest detects damage. It does not detect forgery: whoever can write the file can compute the right digest.
package sealed

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"

	"github.com/sineferro/libhootl/files/bounded"
	"github.com/sineferro/libhootl/files/wholefile"
)

// The reasons for which Read refuses a file. It returns only one of them.
var (
	// ErrOther means that the file is of another program or another kind, or is not a file of this package at all.
	ErrOther = errors.New("not such a file")
	// ErrVersion means that the file has another version. It may be damaged as well: Read does not check that.
	ErrVersion = errors.New("of another version")
	// ErrDamaged means that the file was changed or cut.
	ErrDamaged = errors.New("damaged")
)

// Format describes one kind of file. Program and Kind are one word each.
type Format struct {
	Program, Kind string
	// Version is the version of the form of the state. Change it when an older program would misread a new state, or this program
	// an old one. A program that can read older versions has one Format for each. It tries the newest first, and the next one
	// after ErrVersion.
	Version int
	// Most is the greatest size of a file in bytes, with its first line. A longer state is not written, because Read would refuse
	// it.
	Most int64
}

// New saves a state in a new file. If the file exists already, the error is an fs.ErrExist. New calls state only after it could
// create a file, and returns the error of state as it is. If the state is too long, the error is a bounded.ErrTooLong.
func (f Format) New(path string, state func() ([]byte, error)) error {
	return wholefile.New(path, f.seal(path, state))
}

// Replace saves a state as New does, but replaces the file if it exists. After an error the file has either the old state or the
// new one, whole.
func (f Format) Replace(path string, state func() ([]byte, error)) error {
	return wholefile.Replace(path, f.seal(path, state))
}

func (f Format) seal(path string, state func() ([]byte, error)) func(*os.File) error {
	return func(w *os.File) error {
		body, err := state()
		if err != nil {
			return err
		}
		line := f.words() + strconv.Itoa(f.Version) + " " + digest(body) + "\n"
		if int64(len(line))+int64(len(body)) > f.Most {
			err := fmt.Errorf("%w: the limit is %d bytes", bounded.ErrTooLong, f.Most)
			return &fs.PathError{Op: "write", Path: path, Err: err}
		}
		if _, err := w.WriteString(line); err != nil {
			return err
		}
		_, err = w.Write(body)
		return err
	}
}

// Read returns the state in a file. The error is ErrOther, ErrVersion or ErrDamaged, a bounded.ErrTooLong for a file that is
// longer than Most, or an error of the file system such as fs.ErrNotExist.
func (f Format) Read(path string) ([]byte, error) {
	file, err := bounded.Open(path)
	if errors.Is(err, bounded.ErrNotRegular) {
		return nil, &fs.PathError{Op: "open", Path: path, Err: fmt.Errorf("%w: %w", ErrOther, bounded.ErrNotRegular)}
	} else if err != nil {
		return nil, err
	}
	defer file.Close()
	state, err := f.unseal(bufio.NewReader(file))
	if _, is := errors.AsType[*fs.PathError](err); err != nil && !is {
		err = &fs.PathError{Op: "read", Path: path, Err: err}
	}
	return state, err
}

func (f Format) unseal(r *bufio.Reader) ([]byte, error) {
	// A file of something else gets ErrOther even if it is too long.
	begins, err := r.Peek(r.Size())
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if _, err := f.sealed(begins); err != nil {
		return nil, err
	}
	b, err := bounded.Read(r, f.Most)
	if err != nil {
		return nil, err
	}
	rest, err := f.sealed(b)
	if err != nil {
		return nil, err
	}
	sum, state, ended := bytes.Cut(rest, []byte("\n"))
	if !ended || string(sum) != digest(state) {
		return nil, ErrDamaged
	}
	return state, nil
}

// sealed returns what follows the version. In this version that is the digest and the state. Other versions may have something
// else.
func (f Format) sealed(b []byte) ([]byte, error) {
	b, is := bytes.CutPrefix(b, []byte(f.words()))
	if !is {
		return nil, ErrOther
	}
	version, rest, ended := bytes.Cut(b, []byte(" "))
	switch {
	case !ended: // it may be the beginning of another number
		return nil, ErrDamaged
	case string(version) != strconv.Itoa(f.Version):
		return nil, ErrVersion
	}
	return rest, nil
}

func (f Format) words() string { return f.Program + " " + f.Kind + " " }

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
