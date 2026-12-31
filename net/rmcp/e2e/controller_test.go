// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"crypto/rand"
	"encoding/binary"
	"net"
	"slices"
	"sync"
	"testing"

	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/net/rmcp"
)

// The commands that the controller knows, of the application function, and the one function of its own, whose commands give
// back their data.
const (
	application = 0x06
	oem         = 0x30

	getDevice       = 0x01
	getCapabilities = 0x38
	setPrivilege    = 0x3b
	closeSession    = 0x3c
	activate        = 0x48
	deactivate      = 0x49
	getSuites       = 0x54
)

const (
	user     = "operator"
	password = "right-password"
)

// device is an answer to Get Device ID.
var device = []byte{0x20, 1, 3, 0x07, 0x02, 0xbf, 0, 0, 0, 0, 0}

// controller is a management controller with one user, and with a console whose host says prompt.
type controller struct {
	t      *testing.T
	conn   *net.UDPConn
	key    rmcp.Key // the user's
	bmc    rmcp.Key
	most   ipmi.Privilege
	suites []uint8
	prompt string

	sessions map[uint32]*session

	mu    sync.Mutex
	opens []session // each that was opened, as it was then
	typed []byte
}

type session struct {
	hand   rmcp.Handshake
	level  ipmi.Privilege
	cipher rmcp.Cipher
	window rmcp.Window
	sent   uint32
	open   bool
}

// serve serves a controller until the test ends.
func serve(t *testing.T, c *controller) *controller {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	c.t, c.conn, c.key, c.sessions = t, conn, key(t, password), map[uint32]*session{}
	if c.most == 0 {
		c.most = ipmi.PrivilegeAdministrator
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		b := make([]byte, 1<<16)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(b)
			if err != nil {
				return
			}
			for _, answer := range c.take(b[:n]) {
				_, _ = conn.WriteToUDPAddrPort(answer, from)
			}
		}
	}()
	t.Cleanup(func() { conn.Close(); <-done })
	return c
}

func key(t *testing.T, secret string) rmcp.Key {
	t.Helper()
	k, err := rmcp.NewKey([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (c *controller) port() int { return c.conn.LocalAddr().(*net.UDPAddr).Port }

// opened is the sessions that were opened so far.
func (c *controller) opened() []session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.opens)
}

func (c *controller) keys() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.typed)
}

func (c *controller) take(b []byte) [][]byte {
	d, err := rmcp.Decode(b, 1<<16)
	if err != nil {
		c.t.Errorf("a datagram of %d bytes: %v", len(b), err)
		return nil
	}
	switch d := d.(type) {
	case rmcp.Ping:
		return c.encode(rmcp.Pong{Tag: d.Tag, Enterprise: rmcp.ASFEnterprise, Entities: rmcp.EntitiesIPMI})
	case rmcp.Legacy:
		return c.encode(rmcp.Legacy{Payload: c.command(d.Payload, nil)})
	case rmcp.Packet:
		if d.SessionID != 0 {
			return c.inSession(d)
		}
		if d.Type == rmcp.PayloadIPMI {
			return c.encode(rmcp.Packet{Payload: c.command(d.Payload, nil)})
		}
		if answer := c.setUp(d.Type, d.Payload); answer != nil {
			return c.encode(rmcp.Packet{Type: d.Type + 1, Payload: answer})
		}
	}
	return nil
}

func (c *controller) encode(d rmcp.Datagram) [][]byte {
	b, err := rmcp.Encode(d)
	if err != nil {
		c.t.Errorf("an answer: %v", err)
		return nil
	}
	return [][]byte{b}
}

// marshal is a message as it goes out.
func (c *controller) marshal(m interface{ MarshalBinary() ([]byte, error) }) []byte {
	b, err := m.MarshalBinary()
	if err != nil {
		c.t.Errorf("a message: %v", err)
	}
	return b
}

// setUp answers a message of a session's setup.
func (c *controller) setUp(kind uint8, b []byte) []byte {
	malformed := func(err error) []byte {
		c.t.Errorf("a message of the kind %#x: %v", kind, err)
		return nil
	}
	switch kind {
	case rmcp.PayloadOpenRequest:
		m, err := rmcp.ParseOpenRequest(b)
		if err != nil {
			return malformed(err)
		}
		return c.marshal(c.propose(m))
	case rmcp.PayloadRAKP1:
		m, err := rmcp.ParseRAKP1(b)
		if err != nil {
			return malformed(err)
		}
		s := c.sessions[m.SystemID]
		if s == nil {
			return c.marshal(rmcp.RAKP2{Tag: m.Tag, Status: rmcp.StatusInvalidSessionID})
		}
		out := rmcp.RAKP2{Tag: m.Tag, ConsoleID: s.hand.ConsoleID}
		switch {
		case m.User != user:
			out.Status = rmcp.StatusUnauthorizedName
		case m.Role.Privilege() > c.most:
			out.Status = rmcp.StatusUnauthorizedRole
		default:
			s.hand.ConsoleRandom, s.hand.Role, s.hand.User = m.ConsoleRandom, m.Role, m.User
			_, _ = rand.Read(s.hand.SystemRandom[:])
			_, _ = rand.Read(s.hand.SystemGUID[:])
			out.SystemRandom, out.SystemGUID = s.hand.SystemRandom, s.hand.SystemGUID
			out.Code, err = s.hand.RAKP2Code(c.key)
			if err != nil {
				return malformed(err)
			}
		}
		return c.marshal(out)
	case rmcp.PayloadRAKP3:
		m, err := rmcp.ParseRAKP3(b)
		if err != nil {
			return malformed(err)
		}
		s := c.sessions[m.SystemID]
		if s == nil || m.Status != rmcp.StatusOK { // a console that tells of its own failure wants no answer
			return nil
		}
		out := rmcp.RAKP4{Tag: m.Tag, ConsoleID: s.hand.ConsoleID}
		if s.hand.VerifyRAKP3(m.Code, c.key) != nil {
			out.Status = rmcp.StatusInvalidCheckValue
			return c.marshal(out)
		}
		if out.Code, err = s.hand.RAKP4Code(c.key, c.bmc); err != nil {
			return malformed(err)
		}
		if s.cipher, err = s.hand.Cipher(c.key, c.bmc); err != nil {
			return malformed(err)
		}
		s.open, s.level = true, ipmi.PrivilegeUser
		c.mu.Lock()
		c.opens = append(c.opens, *s)
		c.mu.Unlock()
		return c.marshal(out)
	}
	c.t.Errorf("a payload of the type %#x", kind)
	return nil
}

func (c *controller) propose(m rmcp.OpenRequest) rmcp.OpenResponse {
	out := rmcp.OpenResponse{Tag: m.Tag, ConsoleID: m.ConsoleID}
	for _, id := range c.suites {
		s, _ := rmcp.LookupSuite(id)
		if slices.Contains(m.Authentication, s.Authentication) && slices.Contains(m.Integrity, s.Integrity) &&
			slices.Contains(m.Confidentiality, s.Confidentiality) {
			out.Privilege, out.SystemID = c.most, 0x1000+uint32(len(c.sessions))
			out.Authentication, out.Integrity, out.Confidentiality = s.Authentication, s.Integrity, s.Confidentiality
			c.sessions[out.SystemID] = &session{
				hand: rmcp.Handshake{Suite: s, ConsoleID: m.ConsoleID, SystemID: out.SystemID}}
			return out
		}
	}
	out.Status = rmcp.StatusNoSuiteMatch
	return out
}

func (c *controller) inSession(p rmcp.Packet) [][]byte {
	s := c.sessions[p.SessionID]
	if s == nil || !s.open {
		c.t.Errorf("a packet of the session %#x, which is not open", p.SessionID)
		return nil
	}
	payload, err := s.cipher.Open(p, &s.window)
	if err != nil {
		c.t.Errorf("a packet of the suite %d does not open: %v", s.hand.Suite.ID, err)
		return nil
	}
	if p.Type == rmcp.PayloadSOL {
		return c.console(s, payload)
	}
	out := [][]byte{c.seal(s, rmcp.PayloadIPMI, c.command(payload, s))}
	if m, _ := rmcp.ParseMessage(payload); m.NetFn == application && m.Command == activate {
		out = append(out, c.seal(s, rmcp.PayloadSOL, c.marshal(rmcp.SOL{Sequence: 1, Data: []byte(c.prompt)})))
	}
	return out
}

func (c *controller) seal(s *session, kind uint8, payload []byte) []byte {
	var iv [16]byte
	_, _ = rand.Read(iv[:])
	s.sent++
	b, err := s.cipher.Seal(rmcp.Packet{Type: kind, SessionID: s.hand.ConsoleID, Sequence: s.sent, Payload: payload}, iv)
	if err != nil {
		c.t.Errorf("a packet of the suite %d: %v", s.hand.Suite.ID, err)
	}
	return b
}

// console takes what is typed, and acknowledges it.
func (c *controller) console(s *session, payload []byte) [][]byte {
	m, err := rmcp.ParseSOL(payload)
	if err != nil {
		c.t.Errorf("a packet of the console: %v", err)
		return nil
	}
	if m.Sequence == 0 {
		return nil
	}
	c.mu.Lock()
	c.typed = append(c.typed, m.Data...)
	c.mu.Unlock()
	return [][]byte{c.seal(s, rmcp.PayloadSOL, c.marshal(rmcp.SOL{Acked: m.Sequence, Accepted: uint8(len(m.Data))}))}
}

// command answers a command, of a session or of none.
func (c *controller) command(b []byte, s *session) []byte {
	m, err := rmcp.ParseMessage(b)
	if err != nil {
		c.t.Errorf("a command: %v", err)
		return nil
	}
	const notNow, unknown = 0xd4, 0xc1
	out := rmcp.Message{To: m.From, ToLUN: m.FromLUN, From: m.To, FromLUN: m.ToLUN, NetFn: m.NetFn + 1,
		Sequence: m.Sequence, Command: m.Command}
	switch open := s != nil; {
	case m.NetFn == application && m.Command == getCapabilities:
		out.Data = []byte{1, 0x80, 4, 2, 0, 0, 0, 0} // what a channel of IPMI 2.0 alone has
	case m.NetFn == application && m.Command == getSuites && len(m.Data) == 3:
		var records []byte
		for _, id := range c.suites {
			suite, _ := rmcp.LookupSuite(id)
			records = suite.AppendRecord(records)
		}
		from := min(int(m.Data[2]&0x3f)*16, len(records))
		out.Data = append([]byte{1}, records[from:min(from+16, len(records))]...)
	case !open:
		out.Completion = notNow
	case m.NetFn == oem:
		out.Data = m.Data
	case m.NetFn != application:
		out.Completion = unknown
	case m.Command == getDevice:
		out.Data = device
	case m.Command == setPrivilege && len(m.Data) == 1:
		if level := ipmi.Privilege(m.Data[0]); level > c.most {
			out.Completion = 0x81
		} else if level != 0 {
			s.level = level
		}
		out.Data = []byte{byte(s.level)}
	case m.Command == activate:
		out.Data = binary.LittleEndian.AppendUint16(make([]byte, 4), rmcp.MaxSOL)
		out.Data = binary.LittleEndian.AppendUint16(out.Data, rmcp.MaxSOL)
		out.Data = binary.LittleEndian.AppendUint16(out.Data, uint16(c.port()))
		out.Data = append(out.Data, 0xff, 0xff) // no VLAN
	case m.Command == deactivate, m.Command == closeSession:
	default:
		out.Completion = unknown
	}
	if out.Completion != 0 {
		out.Data = nil
	}
	return c.marshal(out)
}
