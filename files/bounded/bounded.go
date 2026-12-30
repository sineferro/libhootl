// SPDX-License-Identifier: BSD-3-Clause

// Package bounded reads files and streams up to a limit. Use it for input that may be longer than expected or may never end, such
// as a file that a user named or the answer of a device.
//
// Input over the limit is an error. It is never cut off silently, because a text that was cut looks like a damaged one.
//
// In an HTTP server, use net/http's MaxBytesReader for the body of a request instead. It also closes the connection.
package bounded

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"syscall"
)

var (
	// ErrTooLong says that the input has more bytes than the limit.
	ErrTooLong = errors.New("too long")
	// ErrNotRegular says that a path leads to a directory, a pipe, a socket or a device.
	ErrNotRegular = errors.New("not a regular file")
)

// Read reads all of r, which may have at most most bytes. If r has more, Read stops one byte after the limit and returns an error
// that wraps ErrTooLong and states the limit. Any other error comes from r. With an error, Read returns no bytes.
func Read(r io.Reader, most int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, min(most, math.MaxInt64-1)+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > most {
		return nil, fmt.Errorf("%w: the limit is %d bytes", ErrTooLong, most)
	}
	return b, nil
}

// Open opens a regular file for reading. It follows links. For anything but a regular file it returns ErrNotRegular, because
// opening or reading a pipe can block forever.
//
// Every error is an *fs.PathError. A caller that must not reveal the path can report only its Err.
func Open(path string) (*os.File, error) { return open(path, os.Stat, os.OpenFile) }

// OpenIn is Open for a name inside root. It follows links that stay inside root. Its errors contain the name, but not the path
// of root.
func OpenIn(root *os.Root, name string) (*os.File, error) {
	return open(name, root.Stat, root.OpenFile)
}

func open(path string, stat func(string) (fs.FileInfo, error),
	openFile func(string, int, fs.FileMode) (*os.File, error)) (*os.File, error) {
	// Look before opening: some devices act when they are opened, and so does a program that waits to write to a pipe.
	is, err := stat(path)
	if err != nil {
		return nil, err
	}
	if !is.Mode().IsRegular() {
		return nil, notRegular(path)
	}
	f, err := openFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // the path may lead to something else by now
	if err != nil {
		return nil, err
	}
	if is, err = f.Stat(); err == nil && !is.Mode().IsRegular() {
		err = notRegular(path)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func notRegular(path string) error { return &fs.PathError{Op: "open", Path: path, Err: ErrNotRegular} }

// File reads a regular file of at most most bytes. It combines Open and Read, and its errors are like those of Open.
func File(path string, most int64) ([]byte, error) {
	f, err := Open(path)
	return readAll(f, err, path, most)
}

// FileIn is File for a name inside root. Its errors are like those of OpenIn.
func FileIn(root *os.Root, name string, most int64) ([]byte, error) {
	f, err := OpenIn(root, name)
	return readAll(f, err, name, most)
}

func readAll(f *os.File, err error, path string, most int64) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := Read(f, most)
	if errors.Is(err, ErrTooLong) {
		err = &fs.PathError{Op: "read", Path: path, Err: err}
	}
	return b, err
}
