// SPDX-License-Identifier: BSD-3-Clause

// Package listen opens a listener at an address that a user has given, as IP:PORT or unix:/path. It refuses an address that other
// computers can reach, unless the caller allows that. So a server without TLS stays private to this computer.
package listen

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"strings"

	"github.com/sineferro/libhootl/net/unixsocket"
)

// The reasons why At refuses an address.
var (
	ErrAddress = errors.New("not IP:PORT or unix:/path")
	ErrPublic  = errors.New("other computers can reach this address")
)

const unix = "unix:"

// At opens a listener at address. Set public to true if other computers may reach it, usually because the server has TLS. If
// public is false and the address is not Local, the error wraps ErrPublic, and nothing was opened. Package httpserver checks this
// again.
//
// At takes these forms:
//   - 127.0.0.1:80 or [::1]:80, one address of this computer
//   - 0.0.0.0:80, all of its IPv4 addresses
//   - [::]:80 or :80, all of its addresses
//   - unix:/run/a.sock, a unix socket with an absolute path, made by package unixsocket
//
// With port 0, the system picks a port: see Address. For any other form the error wraps ErrAddress. Host names are refused too,
// even localhost, because the package cannot know where a name leads.
func At(address string, public bool) (net.Listener, error) {
	at, err := check(address, public)
	switch {
	case err != nil:
		return nil, err
	case at.network != "unix":
		return net.Listen(at.network, at.name)
	}
	l, err := unixsocket.Listen(at.name)
	if err != nil {
		return nil, err // l would be a net.Listener that is not nil
	}
	return l, nil
}

// Check returns the error by which At refuses address without trying it, ErrAddress or ErrPublic, or nil. It opens nothing.
// Use it for a setting that is checked before the program listens.
func Check(address string, public bool) error {
	_, err := check(address, public)
	return err
}

func check(address string, public bool) (place, error) {
	at, err := parse(address)
	if err == nil && !at.local && !public {
		err = fmt.Errorf("%s: %w", address, ErrPublic)
	}
	return at, err
}

// Local reports whether only programs on this computer can reach address. That is true for a unix socket and for a loopback
// address, 127.0.0.0/8 or ::1. It is false for an address with a zone, and for any form that At refuses.
func Local(address string) bool {
	at, err := parse(address)
	return err == nil && at.local
}

// Address returns the address of l in a form that At takes. It has the real port if the system picked one.
func Address(l net.Listener) string {
	if a := l.Addr(); a.Network() == "unix" {
		return unix + a.String()
	}
	return l.Addr().String()
}

type place struct {
	network, name string
	local         bool
}

func parse(address string) (place, error) {
	if path, is := strings.CutPrefix(address, unix); is && filepath.IsAbs(path) {
		return place{"unix", path, true}, nil
	}
	every := strings.HasPrefix(address, ":")
	text := address
	if every {
		text = "[::]" + address
	}
	to, err := netip.ParseAddrPort(text)
	if err != nil || to.Addr().Is4In6() && to.Addr().Zone() != "" { // IPv4 has no zones
		return place{}, fmt.Errorf("%q: %w", address, ErrAddress)
	}
	// Pass on the parsed address and not the text, which package net might read in another way.
	ip := to.Addr().Unmap()
	at := place{"tcp", netip.AddrPortFrom(ip, to.Port()).String(), ip.IsLoopback() && ip.Zone() == ""}
	switch {
	case every:
		at.name = fmt.Sprintf(":%d", to.Port()) // unlike [::], it also works on a computer without IPv6
	case ip.Is4():
		at.network = "tcp4" // with "tcp", net would listen on all IPv6 addresses too
	}
	return at, nil
}
