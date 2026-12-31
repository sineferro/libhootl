// SPDX-License-Identifier: BSD-3-Clause

package qmp

import (
	"bytes"

	"github.com/sineferro/libhootl/encoding/jsonwalk"
)

type kind int

const (
	greeting kind = iota + 1
	answer
	event
)

// message is one line from QEMU. Each field is set only for the kind of message named beside it.
type message struct {
	kind    kind
	id      int    // of an answer
	refused bool   // the answer is an error
	why     []byte // of an answer that is an error: the error as JSON, or nil if it is longer than maxData
	value   []byte // of any other answer: the value as JSON
	name    string // of an event
	data    []byte // of an event: its data as JSON, or nil if it has none
}

const (
	maxName = 128 // bytes of an event's name
	// maxData limits the bytes of an event's data, and of an error. QEMU's own events are far shorter. With maxQueue, it keeps
	// the events that wait for the handler within a few MiB.
	maxData = 4 << 10
)

// decode reads one line, which must be a greeting, an answer or an event. It skips members that it does not know, and refuses
// a line that has a known member twice. The byte slices of the message are copies. Errors are jsonwalk.ErrBound and ErrShape.
func decode(line []byte) (message, error) {
	w := jsonwalk.New(line)
	most := len(line)
	var m message
	var id int
	var data, value, why []byte
	var name string
	seen, err := members(w, most, map[string]func() error{
		"QMP":    func() error { return greets(w, most) },
		"return": func() (err error) { value, err = w.Raw(most); return },
		"error":  func() (err error) { why, err = w.Raw(most); return },
		"id":     func() (err error) { id, err = w.Int(20); return },
		"event":  func() (err error) { name, err = w.Text(maxName); return },
		"data":   func() (err error) { data, err = w.Raw(maxData); return },
	})
	if err == nil {
		err = w.End()
	}
	if err != nil {
		return message{}, err
	}
	var primary int
	for _, name := range []string{"QMP", "return", "error", "event"} {
		if seen[name] {
			primary++
		}
	}
	switch {
	case primary != 1:
		return message{}, jsonwalk.ErrShape
	case seen["QMP"]:
		m.kind = greeting
	case seen["event"] && name != "":
		m.kind, m.name, m.data = event, name, bytes.Clone(data)
	case (seen["return"] || seen["error"]) && seen["id"] && id >= 0:
		m.kind, m.id, m.refused = answer, id, seen["error"]
		if seen["return"] {
			m.value = bytes.Clone(value)
		} else if len(why) <= maxData {
			m.why = bytes.Clone(why)
		}
	default:
		return message{}, jsonwalk.ErrShape
	}
	return m, nil
}

// members reads an object. It calls the function in fields for each name found there, skips other names, and returns the names
// that it found. A known name that comes twice is an ErrShape.
func members(w *jsonwalk.Walk, most int, fields map[string]func() error) (map[string]bool, error) {
	seen := make(map[string]bool, len(fields))
	err := w.Members(most, func(name string) error {
		f, ok := fields[name]
		if !ok {
			_, err := w.Raw(most)
			return err
		}
		if seen[name] {
			return jsonwalk.ErrShape
		}
		seen[name] = true
		return f()
	})
	return seen, err
}

// greets reads the greeting, and refuses one without a version of three numbers. Nothing uses the version, but a program that
// does not send one is not QEMU.
func greets(w *jsonwalk.Walk, most int) error {
	var found bool
	_, err := members(w, most, map[string]func() error{"version": func() error {
		_, err := members(w, most, map[string]func() error{"qemu": func() error {
			number := func() error {
				n, err := w.Int(10)
				if err == nil && n < 0 {
					err = jsonwalk.ErrShape
				}
				return err
			}
			seen, err := members(w, most, map[string]func() error{"major": number, "minor": number, "micro": number})
			found = len(seen) == 3
			return err
		}})
		return err
	}})
	if err == nil && !found {
		err = jsonwalk.ErrShape
	}
	return err
}
