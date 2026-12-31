// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/tools/internal/tool"
)

// isText reports whether a value looks like strings, each with a zero byte behind it.
func isText(v []byte) bool {
	if len(v) == 0 || v[0] == 0 || v[len(v)-1] != 0 || bytes.Contains(v, []byte{0, 0}) {
		return false
	}
	for _, c := range v {
		if c != 0 && (c < ' ' || c > '~') {
			return false
		}
	}
	return true
}

// format writes a value as the source of a device tree has it. The tree does not say what a value is, so this is a guess.
func format(v []byte) string {
	var parts []string
	switch {
	case len(v) == 0:
		return ""
	case isText(v):
		for s := range strings.SplitSeq(string(v[:len(v)-1]), "\x00") {
			parts = append(parts, strconv.Quote(s))
		}
		return strings.Join(parts, ", ")
	case len(v)%4 == 0:
		for ; len(v) > 0; v = v[4:] {
			parts = append(parts, fmt.Sprintf("0x%x", binary.BigEndian.Uint32(v)))
		}
		return "<" + strings.Join(parts, " ") + ">"
	default:
		return fmt.Sprintf("[% x]", v)
	}
}

// parse reads what format writes.
func parse(s string) (v []byte, err error) {
	wrong := fmt.Errorf(`%q is no value. Write strings as "a", "b", numbers of 32 bits as <1 0x2>, bytes as [00 ff]`, s)
	rest := strings.TrimSpace(s)
	if rest == "" {
		return nil, nil
	}
	for {
		part := ""
		switch rest[0] {
		case '"':
			if part, err = strconv.QuotedPrefix(rest); err != nil {
				return nil, wrong
			}
			text, err := strconv.Unquote(part)
			if err != nil || strings.Contains(text, "\x00") {
				return nil, wrong
			}
			v = append(append(v, text...), 0)
		case '<', '[':
			end := strings.IndexByte(rest, rest[0]+2) // the closing one
			if end < 0 {
				return nil, wrong
			}
			part = rest[:end+1]
			words := strings.Fields(part[1:end])
			if len(words) == 0 {
				return nil, wrong
			}
			if part[0] == '[' {
				b, err := hex.DecodeString(strings.Join(words, ""))
				if err != nil {
					return nil, wrong
				}
				v = append(v, b...)
				break
			}
			for _, word := range words {
				n, err := tool.ParseNumber(word)
				if err != nil || n > math.MaxUint32 {
					return nil, wrong
				}
				v = binary.BigEndian.AppendUint32(v, uint32(n)) //nolint:gosec // it is in the range
			}
		default:
			return nil, wrong
		}
		if rest = strings.TrimSpace(rest[len(part):]); rest == "" {
			return v, nil
		}
		if rest[0] != ',' {
			return nil, wrong
		}
		if rest = strings.TrimSpace(rest[1:]); rest == "" {
			return nil, wrong
		}
	}
}
