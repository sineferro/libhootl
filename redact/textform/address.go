// SPDX-License-Identifier: BSD-3-Clause

package textform

import (
	"net/netip"
	"strings"
)

// quad reads a dotted quad, zero-padded octets included.
func quad(t string) (netip.Addr, bool) {
	var b [4]byte
	parts := strings.Split(t, ".")
	if len(parts) != 4 {
		return netip.Addr{}, false
	}
	for k, p := range parts {
		n := 0
		for _, c := range []byte(p) {
			n = 10*n + int(c-'0')
		}
		if p == "" || len(p) > 3 || n > 255 {
			return netip.Addr{}, false
		}
		b[k] = byte(n)
	}
	return netip.AddrFrom4(b), true
}

// versionWords are what a version is written against.
var versionWords = map[string]bool{"b": true, "r": true, "v": true, "bios": true, "bmc": true, "build": true, "cpld": true,
	"firmware": true, "fw": true, "rel": true, "release": true, "rev": true, "sw": true, "vbios": true, "ver": true,
	"version": true}

// hostStart is where the name that an address at i of v ends starts, as in node10.0.0.7; -1 where the letters before the
// address are none or a version's word.
func hostStart(v string, i int) int {
	at := i
	for at > 0 && isLetter(v[at-1]) {
		at--
	}
	if at == i || versionWords[strings.ToLower(v[at:i])] {
		return -1
	}
	for at > 0 && (alnum(v[at-1]) || v[at-1] == '-' || v[at-1] == '_') {
		at--
	}
	return at
}

func ipv4(v string, o Options, add adder) {
	for i := 0; i < len(v); {
		if !digit(v[i]) {
			i++
			continue
		}
		j := i
		for j < len(v) && (digit(v[j]) || v[j] == '.' && j+1 < len(v) && digit(v[j+1])) {
			j++
		}
		if t := v[i:j]; strings.Count(t, ".") == 3 && len(t) <= 15 {
			left := i > 0 && (alnum(v[i-1]) || v[i-1] == '.' && i > 1 && digit(v[i-2]))
			right := j < len(v) && alnum(v[j])
			if a, ok := quad(t); ok && !right && !o.invented(IPv4, a.String()) {
				if at := hostStart(v, i); !left {
					add(i, j, IPv4)
				} else if a.IsPrivate() && at >= 0 {
					add(at, j, HostAddress)
				}
			}
		}
		i = j
	}
}

// isPairGroups says whether t is eight pairs or more, which netip takes for an address and is a GUID.
func isPairGroups(t string) bool {
	groups := strings.Split(t, ":")
	if len(groups) < 8 {
		return false
	}
	for _, g := range groups {
		if len(g) != 2 || !isHex(g[0]) || !isHex(g[1]) {
			return false
		}
	}
	return true
}

func ipv6(v string, o Options, add adder) {
	for i := 0; i < len(v); {
		if !isHex(v[i]) && v[i] != ':' {
			i++
			continue
		}
		j := i
		for j < len(v) && (isHex(v[j]) || v[j] == ':' || v[j] == '.') {
			j++
		}
		t := v[i:j]
		if strings.Count(t, ":") >= 2 && (i == 0 || !alnum(v[i-1])) && (j >= len(v) || !alnum(v[j])) {
			start := i
			for strings.HasPrefix(t, ":") && !strings.HasPrefix(t, "::") {
				t, start = t[1:], start+1
			}
			t = strings.TrimRight(t, ".")
			if strings.HasSuffix(t, ":") && !strings.HasSuffix(t, "::") {
				t = t[:len(t)-1]
			}
			if a, err := netip.ParseAddr(t); err == nil && !isPairGroups(t) && !o.invented(kindOf(a), a.Unmap().String()) {
				add(start, start+len(t), IPv6)
			}
		}
		i = j
	}
}

// kindOf is IPv4 for an address of IPv4 in one of IPv6.
func kindOf(a netip.Addr) Kind {
	if a.Is4In6() {
		return IPv4
	}
	return IPv6
}
