// SPDX-License-Identifier: BSD-3-Clause

package replace

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	"github.com/sineferro/libhootl/hwid"
	"github.com/sineferro/libhootl/redact/credential"
)

// Form is how a value was written where it was found. It holds nothing of the value itself.
type Form struct {
	// Notation is that of a number or an IP address, with a 0 for each digit, or an A if the digits were in upper case, as in
	// AA:AA:AA:AA:AA:AA. It is empty for an address in its usual notation, and for all else.
	Notation string
	Case     Case    // of all but a number
	Derived  Derived // for a GUID that was made from the MAC address that is the value
	// Escapes are those that the text stood in, the innermost first.
	Escapes []Escape
}

// Case is how the letters of a value were written.
type Case uint8

// The cases.
const (
	AsIs  Case = iota // as the value has them, or mixed in another way
	Lower             // all in lower case, and the value has them otherwise
	Upper             // all in upper case, and the value has them otherwise
)

// Derived says how a GUID was made from a MAC address.
type Derived uint8

// The ways, those first that hwid.Digits.GUIDs has, in its order.
const (
	NotDerived  Derived = iota
	EUI64               // with fffe in the middle
	EUI64Turned         // the same, with the bit of a local address turned
	Middle0300          // with 0300 in the middle
	MiddleFFFF          // with ffff in the middle, as in the serial number of a PCI Express device
)

const middleFFFF = "ffff"

// Write returns the value now in the form f. A form of a number needs a number of as many digits, or gives "".
func (f Form) Write(now string) string {
	out := now
	switch digits := hwid.ReadAny(now); {
	case f.Derived == MiddleFFFF:
		if len(digits) != hwid.MACDigits {
			return ""
		}
		out = (digits[:6] + middleFFFF + digits[6:]).WriteAs(f.Notation)
	case f.Derived != NotDerived:
		guids := digits.GUIDs()
		if len(guids) < int(f.Derived) {
			return ""
		}
		out = guids[f.Derived-1].WriteAs(f.Notation)
	case f.Notation == "":
		out = f.Case.write(now)
	default:
		if a, err := netip.ParseAddr(now); err == nil && digits == "" {
			out = f.Case.write(writeAddress(a, f.Notation))
		} else {
			out = digits.WriteAs(f.Notation)
		}
	}
	for _, e := range f.Escapes {
		out = e.write(out)
	}
	return out
}

func (c Case) write(v string) string {
	switch c {
	case Lower:
		return strings.ToLower(v)
	case Upper:
		return strings.ToUpper(v)
	}
	return v
}

// caseOf is the case in which found writes the value was.
func caseOf(found, was string) Case {
	low, up := strings.ToLower(found), strings.ToUpper(found)
	switch {
	case found == was, low == up:
		return AsIs
	case found == low:
		return Lower
	case found == up:
		return Upper
	}
	return AsIs
}

// notationOf is a number as it was found, with its digits taken out.
func notationOf(found string) string {
	digit := "0"
	if strings.ContainsAny(found, "ABCDEF") && !strings.ContainsAny(found, "abcdef") {
		digit = "A"
	}
	return hwid.Overwrite(found, strings.Repeat(digit, len(hwid.Hex(found))))
}

// The notations of an address other than the usual: with all the zeros that it may have.
const (
	padded4 = "000.000.000.000"
	mapped4 = "::ffff:0.0.0.0" // one of IPv4 in one of IPv6
	padded6 = "0000:0000:0000:0000:0000:0000:0000:0000"
	full6   = "0:0:0:0:0:0:0:0" // each group without the zeros before it
)

func addressNotation(found string) string {
	switch {
	case !strings.Contains(found, ":"):
		for o := range strings.SplitSeq(found, ".") {
			if len(o) > 1 && o[0] == '0' {
				return padded4
			}
		}
	case strings.Count(found, ":") == 7 && !strings.Contains(found, "::"):
		for g := range strings.SplitSeq(found, ":") {
			if len(g) > 1 && g[0] == '0' {
				return padded6
			}
		}
		return full6
	}
	return ""
}

func writeAddress(a netip.Addr, notation string) string {
	groups := func(format string) string {
		b := a.As16()
		out := make([]string, 0, 8)
		for i := 0; i < len(b); i += 2 {
			out = append(out, fmt.Sprintf(format, binary.BigEndian.Uint16(b[i:])))
		}
		return strings.Join(out, ":")
	}
	switch {
	case notation == padded4 && a.Is4():
		b := a.As4()
		return fmt.Sprintf("%03d.%03d.%03d.%03d", b[0], b[1], b[2], b[3])
	case notation == mapped4 && a.Is4():
		return "::ffff:" + a.String()
	case notation == padded6 && a.Is6():
		return groups("%04x")
	case notation == full6 && a.Is6():
		return groups("%x")
	}
	return a.String()
}

// Escape is a way in which signs of a text were escaped. Letters and digits are never written escaped.
type Escape struct {
	Code Code
	// Signs are those that were escaped where the value was found, though they need not be.
	Signs string
	// Lower says that the hex digits of the escapes were in lower case.
	Lower bool
}

// Code is what a text was escaped for.
type Code uint8

// The codes.
const (
	Path  Code = iota + 1 // the path of a URL: %2F
	Query                 // the query of a URL, where a + is a blank
	JSON                  // JSON, or a language that writes strings as it does: \/ and \u002f
	HTML                  // HTML and XML: &amp;
)

func (e Escape) write(v string) string {
	if credential.Marked(v) && (e.Code == JSON || e.Code == HTML) {
		return v // others look for a redaction as it is
	}
	var b strings.Builder
	for i := range len(v) {
		c := v[i]
		if !alnum(c) && (strings.IndexByte(e.Signs, c) >= 0 || e.needs(c)) {
			b.WriteString(e.one(c))
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// needs says whether c cannot stand as it is.
func (e Escape) needs(c byte) bool {
	switch e.Code {
	case Path:
		return url.PathEscape(string([]byte{c})) != string([]byte{c})
	case Query:
		return url.QueryEscape(string([]byte{c})) != string([]byte{c})
	case JSON:
		return c == '"' || c == '\\' || c < 0x20
	}
	return c == '&' || c == '<' || c == '>'
}

var (
	jsonShort = map[byte]string{'"': `\"`, '\\': `\\`, '/': `\/`, '\n': `\n`, '\r': `\r`, '\t': `\t`, '\b': `\b`, '\f': `\f`}
	htmlNames = map[byte]string{'&': "&amp;", '<': "&lt;", '>': "&gt;", '"': "&quot;"}
)

func (e Escape) one(c byte) string {
	digits := hex.EncodeToString([]byte{c})
	if !e.Lower {
		digits = strings.ToUpper(digits)
	}
	switch short := jsonShort[c]; {
	case e.Code == Query && c == ' ' && strings.IndexByte(e.Signs, ' ') < 0:
		return "+"
	case e.Code == Path || e.Code == Query:
		return "%" + digits
	case e.Code == JSON && short != "":
		return short
	case e.Code == JSON:
		return `\u00` + digits
	case htmlNames[c] != "":
		return htmlNames[c]
	}
	return fmt.Sprintf("&#%d;", c)
}
