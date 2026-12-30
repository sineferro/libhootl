// SPDX-License-Identifier: BSD-3-Clause

// Package duration has a length of time that is written as text, such as 30s, 20ms or 1m30s. Use it in JSON, in YAML, in saved
// files and in the queries of an HTTP API. Package api/operator describes it in the document of an API.
package duration

import (
	"strings"
	"time"
)

// Duration is a length of time. It is written in its shortest form: 1h, and not 1h0m0s. The text is plain ASCII, with us for
// microseconds.
//
// Duration is a struct, and not a kind of integer, so that huma reads it as text in a query too. In a JSON struct, leave a
// length of 0 out with omitzero: omitempty never leaves out a struct.
type Duration struct{ time.Duration }

// Of returns d as a Duration.
func Of(d time.Duration) Duration { return Duration{d} }

// Pattern is a regular expression for JSON Schema. It allows every ASCII text that UnmarshalText takes. It also allows lengths
// that are too long for a Duration, which UnmarshalText refuses.
const Pattern = `^[-+]?(0|([0-9.]+(h|m|s|ms|us|ns))+)$`

// String returns the shortest form.
func (d Duration) String() string {
	text := strings.Replace(d.Duration.String(), "\u00b5s", "us", 1)
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

// MarshalText returns the same text as String.
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// UnmarshalText takes every text that time.ParseDuration takes. On an error, d stays as it was. The caller checks whether the
// length is in the range that it wants. The error quotes the text.
func (d *Duration) UnmarshalText(text []byte) error {
	is, err := time.ParseDuration(string(text))
	if err == nil {
		d.Duration = is
	}
	return err
}
