// SPDX-License-Identifier: BSD-3-Clause

package rmcptest

import (
	"context"
	"encoding/binary"
	"errors"

	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/net/rmcp"
)

// Login says how to open a session. Suite is required, and comes from rmcp.LookupSuite.
type Login struct {
	Suite rmcp.Suite
	// Role is sent unchanged in RAKP Message 1. Its privilege level is also sent in the Open Session Request.
	Role rmcp.Role
	User string
	// Leave BMCKey empty if the server has none.
	Password, BMCKey string
}

// Setup is a session setup in progress. Its steps are Open, RAKP1 and RAKP3, in this order. Each sends one message and returns
// the answer. If the answer is a refusal or has a wrong code, the step returns the answer and an error.
type Setup struct {
	// Hand has the values that go into the messages and their codes. Client.Setup fills in the console's id and random number,
	// and the steps fill in the server's. A test may change it between steps to send something else.
	Hand rmcp.Handshake

	c         *Client
	user, bmc rmcp.Key
}

// Setup prepares a session setup. It sends nothing.
func (c *Client) Setup(l Login) (*Setup, error) {
	user, err := rmcp.NewKey([]byte(l.Password))
	if err != nil {
		return nil, err
	}
	bmc, err := rmcp.NewKey([]byte(l.BMCKey))
	if err != nil {
		return nil, err
	}
	id := c.draw()
	return &Setup{c: c, user: user, bmc: bmc, Hand: rmcp.Handshake{Suite: l.Suite, Role: l.Role, User: l.User,
		ConsoleID: max(1, binary.LittleEndian.Uint32(id[:])), ConsoleRandom: c.draw()}}, nil
}

// Login opens a session with all steps of a Setup, and stops at the first that fails. If the passwords of the console and the
// server differ, Login tells the server so in RAKP Message 3, as a real console does. That is how the server learns of the
// failed login. The error is then rmcp.ErrIntegrity.
func (c *Client) Login(ctx context.Context, l Login) (*Session, error) {
	u, err := c.Setup(l)
	if err != nil {
		return nil, err
	}
	if _, err := u.Open(ctx); err != nil {
		return nil, err
	}
	_, err = u.RAKP1(ctx)
	if errors.Is(err, rmcp.ErrIntegrity) {
		return nil, errors.Join(err, u.refuse(ctx))
	}
	if err != nil {
		return nil, err
	}
	if _, err := u.RAKP3(ctx); err != nil {
		return nil, err
	}
	return u.Session()
}

// head holds the fields that every answer of a setup has.
type head struct {
	tag    uint8
	status rmcp.Status
	id     uint32
}

// step sends a message of the setup and returns its answer, which has the same tag and the next higher payload type.
func step[T any](ctx context.Context, u *Setup, payloadType, tag uint8, m interface{ MarshalBinary() ([]byte, error) },
	parse func([]byte) (T, error), headOf func(T) head) (T, error) {
	var answer T
	payload, err := m.MarshalBinary()
	if err != nil {
		return answer, err
	}
	request, err := rmcp.Encode(rmcp.Packet{Type: payloadType, Payload: payload})
	if err != nil {
		return answer, err
	}
	err = u.c.exchange(ctx, request, func(d rmcp.Datagram) (bool, error) {
		p, ok := d.(rmcp.Packet)
		if !ok || p.Type != payloadType+1 {
			return false, nil
		}
		a, err := parse(p.Payload)
		if err != nil {
			return false, err
		}
		h := headOf(a)
		// A server that does not know the session does not know the console's id either, and refuses with the id 0.
		if h.tag != tag || h.id != u.Hand.ConsoleID && (h.status == rmcp.StatusOK || h.id != 0) {
			return false, nil
		}
		answer = a
		if h.status != rmcp.StatusOK {
			return true, StatusError{Answer: p.Type, Status: h.status}
		}
		return true, nil
	})
	return answer, err
}

// Open sends the Open Session Request. It proposes only the algorithms of the suite, and returns ErrAnswer if the server
// chooses others.
func (u *Setup) Open(ctx context.Context) (rmcp.OpenResponse, error) {
	s := u.Hand.Suite
	m := rmcp.OpenRequest{Tag: u.c.tag(), Privilege: u.Hand.Role.Privilege(), ConsoleID: u.Hand.ConsoleID,
		Authentication: []rmcp.Authentication{s.Authentication}, Integrity: []rmcp.Integrity{s.Integrity},
		Confidentiality: []rmcp.Confidentiality{s.Confidentiality}}
	a, err := step(ctx, u, rmcp.PayloadOpenRequest, m.Tag, m, rmcp.ParseOpenResponse,
		func(a rmcp.OpenResponse) head { return head{a.Tag, a.Status, a.ConsoleID} })
	if err != nil {
		return a, err
	}
	u.Hand.SystemID = a.SystemID
	if a.Authentication != s.Authentication || a.Integrity != s.Integrity || a.Confidentiality != s.Confidentiality {
		return a, ErrAnswer
	}
	return a, nil
}

// RAKP1 sends RAKP Message 1 and returns Message 2. If the code of Message 2 does not fit the password, the error is
// rmcp.ErrIntegrity. A test may call RAKP3 even then.
func (u *Setup) RAKP1(ctx context.Context) (rmcp.RAKP2, error) {
	m := rmcp.RAKP1{Tag: u.c.tag(), SystemID: u.Hand.SystemID, ConsoleRandom: u.Hand.ConsoleRandom, Role: u.Hand.Role,
		User: u.Hand.User}
	a, err := step(ctx, u, rmcp.PayloadRAKP1, m.Tag, m, rmcp.ParseRAKP2,
		func(a rmcp.RAKP2) head { return head{a.Tag, a.Status, a.ConsoleID} })
	if err != nil {
		return a, err
	}
	u.Hand.SystemRandom, u.Hand.SystemGUID = a.SystemRandom, a.SystemGUID
	return a, u.Hand.VerifyRAKP2(a.Code, u.user)
}

// RAKP3 sends RAKP Message 3 and returns Message 4. If the code of Message 4 does not fit the keys of the session, the error is
// rmcp.ErrIntegrity.
func (u *Setup) RAKP3(ctx context.Context) (rmcp.RAKP4, error) {
	code, err := u.Hand.RAKP3Code(u.user)
	if err != nil {
		return rmcp.RAKP4{}, err
	}
	m := rmcp.RAKP3{Tag: u.c.tag(), SystemID: u.Hand.SystemID, Code: code}
	a, err := step(ctx, u, rmcp.PayloadRAKP3, m.Tag, m, rmcp.ParseRAKP4,
		func(a rmcp.RAKP4) head { return head{a.Tag, a.Status, a.ConsoleID} })
	if err != nil {
		return a, err
	}
	return a, u.Hand.VerifyRAKP4(a.Code, u.user, u.bmc)
}

// refuse ends the setup with a RAKP Message 3 that says that the code of Message 2 is wrong. Servers do not answer it. With a
// fence, refuse returns when the server has read it.
func (u *Setup) refuse(ctx context.Context) error {
	m := rmcp.RAKP3{Tag: u.c.tag(), Status: rmcp.StatusInvalidCheckValue, SystemID: u.Hand.SystemID}
	payload, err := m.MarshalBinary()
	if err != nil {
		return err
	}
	b, err := rmcp.Encode(rmcp.Packet{Type: rmcp.PayloadRAKP3, Payload: payload})
	if err != nil {
		return err
	}
	if u.c.Fence {
		err = u.c.exchange(ctx, b, func(rmcp.Datagram) (bool, error) { return false, nil })
		if errors.Is(err, ErrSilent) {
			return nil
		}
		return err
	}
	return u.c.transmit(ctx, b)
}

// Session returns the session that the steps opened. It sends nothing and does not check that the steps succeeded, so a test
// can get a Session that the server does not have.
func (u *Setup) Session() (*Session, error) {
	cipher, err := u.Hand.Cipher(u.user, u.bmc)
	if err != nil {
		return nil, err
	}
	return &Session{ID: u.Hand.SystemID, Sequence: 1, c: u.c, console: u.Hand.ConsoleID, cipher: cipher}, nil
}

// Session is an RMCP+ session, as the console sees it.
type Session struct {
	// ID is the server's id of the session. Sequence is the sequence number of the next packet; Seal increments it. A test may
	// set both to send wrong ones.
	ID, Sequence uint32

	c       *Client
	console uint32
	cipher  rmcp.Cipher
	window  rmcp.Window
}

// Seal returns the datagram of the session's next packet, with this payload. It does not send it.
func (s *Session) Seal(payloadType uint8, payload []byte) ([]byte, error) {
	b, err := s.cipher.Seal(rmcp.Packet{Type: payloadType, SessionID: s.ID, Sequence: s.Sequence, Payload: payload},
		s.c.draw())
	s.Sequence = max(1, s.Sequence+1) // zero is no sequence number
	return b, err
}

// Command runs a command in the session. It is like Client.Command otherwise.
func (s *Session) Command(ctx context.Context, netFn, command uint8, data ...byte) (rmcp.Message, error) {
	return s.c.command(ctx, netFn, command, data,
		func(b []byte) ([]byte, error) { return s.Seal(rmcp.PayloadIPMI, b) },
		func(d rmcp.Datagram) ([]byte, error) {
			p, ok := d.(rmcp.Packet)
			if !ok || p.SessionID != s.console || p.Type != rmcp.PayloadIPMI {
				return nil, nil
			}
			return s.cipher.Open(p, &s.window)
		})
}

// SetPrivilege asks the server for a privilege level, and returns the level that the session has afterwards. Level zero changes
// nothing.
func (s *Session) SetPrivilege(ctx context.Context, level ipmi.Privilege) (ipmi.Privilege, error) {
	m, err := s.Command(ctx, ipmi.NetFnApp, ipmi.CommandSetPrivilege, byte(level))
	if err != nil {
		return 0, err
	}
	if len(m.Data) != 1 {
		return 0, ErrAnswer
	}
	return ipmi.Privilege(m.Data[0]), nil
}

// Close asks the server to close the session.
func (s *Session) Close(ctx context.Context) error {
	_, err := s.Command(ctx, ipmi.NetFnApp, ipmi.CommandCloseSession, binary.LittleEndian.AppendUint32(nil, s.ID)...)
	return err
}
