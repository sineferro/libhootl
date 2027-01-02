// SPDX-License-Identifier: BSD-3-Clause

package timings

import (
	"cmp"
	"encoding/json"
	"io"
	"slices"
	"strings"
)

// maxHeld is how much output of tests that have not ended is held back.
const maxHeld = 16 << 20

type recorder struct {
	out  io.Writer
	held map[[2]string][]byte
	size int
}

// Record copies the events of go test -json from in to file, and writes to out what go test without -json would show,
// more or less: what the packages say, and what the tests say that failed or did not end.
func Record(in io.Reader, file, out io.Writer) error {
	r := &recorder{out: out, held: map[[2]string][]byte{}}
	err := lines(in, func(part []byte, _ int, long, _ bool) error {
		if _, err := file.Write(part); err != nil {
			return err
		}
		var e struct{ Action, Package, Test, Output string }
		if long || json.Unmarshal(part, &e) != nil || e.Action == "" {
			_, err := out.Write(part)
			return err
		}
		key := [2]string{e.Package, e.Test}
		switch {
		case e.Action == "build-output", e.Action == "output" && e.Test == "":
			if e.Output != "PASS\n" {
				return r.show([]byte(e.Output))
			}
		case e.Action == "output":
			if strings.HasPrefix(e.Output, "=== ") {
				return nil
			}
			r.held[key] = append(r.held[key], e.Output...)
			if r.size += len(e.Output); r.size > maxHeld {
				return r.flush(func([2]string) bool { return true })
			}
		case e.Test == "" && (e.Action == "fail" || e.Action == "pass" || e.Action == "skip"):
			return r.flush(func(k [2]string) bool { return k[0] == e.Package })
		case e.Action == "fail":
			return r.flush(func(k [2]string) bool { return k == key })
		case e.Action == "pass", e.Action == "skip":
			r.size -= len(r.held[key])
			delete(r.held, key)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return r.flush(func([2]string) bool { return true })
}

func (r *recorder) show(text []byte) error {
	_, err := r.out.Write(text)
	return err
}

// flush shows what is held of the tests that of picks, in the order of their names.
func (r *recorder) flush(of func([2]string) bool) error {
	var picked [][2]string
	for k := range r.held {
		if of(k) {
			picked = append(picked, k)
		}
	}
	slices.SortFunc(picked, func(a, b [2]string) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1])) })
	for _, k := range picked {
		text := r.held[k]
		r.size -= len(text)
		delete(r.held, k)
		if err := r.show(text); err != nil {
			return err
		}
	}
	return nil
}
