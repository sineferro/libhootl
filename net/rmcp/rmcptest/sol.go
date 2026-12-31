// SPDX-License-Identifier: BSD-3-Clause

package rmcptest

import (
	"context"
	"encoding/binary"
	"errors"
	"slices"

	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/net/rmcp"
)

// ErrDeactivated means that the server has ended serial over LAN.
var ErrDeactivated = errors.New("rmcptest: serial over LAN deactivated")

const (
	activatePayload   = 0x48
	deactivatePayload = 0x49
)

// solPayload is how the payload commands name serial over LAN: the payload type, and instance 1.
var solPayload = []byte{rmcp.PayloadSOL, 1}

// SOL is serial over LAN in a session. Packets that arrive during another call are kept for Next, Type and Read.
type SOL struct {
	// Sequence is the number of the last packet that Type sent. A test may set it to change the number of the next.
	Sequence uint8
	// The server's answer to the activation: the largest payload to the server, the largest payload from it, and its UDP port.
	Inbound, Outbound, Port uint16

	s     *Session
	came  []rmcp.SOL
	heard uint8 // the number of the last packet that Read took, 0 before the first
}

// Activate starts serial over LAN in the session. Its packets are protected as all packets of the session are. It returns
// ErrAnswer if the server's answer has a wrong form.
func (s *Session) Activate(ctx context.Context) (*SOL, error) {
	const protected = 0xc0
	// The server may send packets of serial over LAN before its answer, so they need a place to go to now.
	p := &SOL{s: s}
	before := s.c.sol[s.console]
	s.c.sol[s.console] = p
	m, err := s.Command(ctx, ipmi.NetFnApp, activatePayload, append(solPayload, protected, 0, 0, 0)...)
	if err == nil && (len(m.Data) != 12 || m.Data[0]&1 != 0) {
		err = ErrAnswer
	}
	if err != nil {
		if delete(s.c.sol, s.console); before != nil {
			s.c.sol[s.console] = before
		}
		return nil, err
	}
	p.Inbound, p.Outbound = binary.LittleEndian.Uint16(m.Data[4:]), binary.LittleEndian.Uint16(m.Data[6:])
	p.Port = binary.LittleEndian.Uint16(m.Data[8:])
	return p, nil
}

// Deactivate asks the server to end serial over LAN.
func (p *SOL) Deactivate(ctx context.Context) error {
	_, err := p.s.Command(ctx, ipmi.NetFnApp, deactivatePayload, append(solPayload, 0, 0, 0, 0)...)
	return err
}

// Send sends a packet unchanged and does not wait for an acknowledgement. The datagram goes through Client.Outgoing.
func (p *SOL) Send(ctx context.Context, m rmcp.SOL) error {
	b, err := m.MarshalBinary()
	if err != nil {
		return err
	}
	if b, err = p.s.Seal(rmcp.PayloadSOL, b); err != nil {
		return err
	}
	return p.s.c.transmit(ctx, b)
}

// Next returns the next packet from the server, unchanged, and does not acknowledge it. If the Client has a fence, Next does not
// wait for a later packet: it returns ErrSilent if none came before the pong.
func (p *SOL) Next(ctx context.Context) (rmcp.SOL, error) {
	return p.next(ctx, func(rmcp.SOL) bool { return true })
}

// next returns the first packet for which take is true. The others stay for later calls.
func (p *SOL) next(ctx context.Context, take func(rmcp.SOL) bool) (rmcp.SOL, error) {
	c := p.s.c
	w := wait{timer: c.clock.NewTimer(c.Wait)}
	defer w.timer.Stop()
	if c.Fence {
		if err := c.fence(ctx, &w); err != nil {
			return rmcp.SOL{}, err
		}
	}
	for seen := 0; ; {
		for ; seen < len(p.came); seen++ {
			if m := p.came[seen]; take(m) {
				p.came = slices.Delete(p.came, seen, seen+1)
				return m, nil
			}
		}
		if c.Fence {
			return rmcp.SOL{}, ErrSilent
		}
		if _, err := c.gather(ctx, &w); err != nil {
			return rmcp.SOL{}, err
		}
	}
}

// Type sends the text in one packet and returns the packet that acknowledges it, whose Accepted is how many characters the
// server took.
func (p *SOL) Type(ctx context.Context, text string) (rmcp.SOL, error) {
	p.Sequence = p.Sequence%15 + 1
	if err := p.Send(ctx, rmcp.SOL{Sequence: p.Sequence, Data: []byte(text)}); err != nil {
		return rmcp.SOL{}, err
	}
	return p.next(ctx, func(m rmcp.SOL) bool { return m.Acked == p.Sequence })
}

// Read returns the characters of the server's next packet and acknowledges it. If the server sends the last packet again, Read
// acknowledges it again and waits for the next. When the server ends serial over LAN, the error is ErrDeactivated.
func (p *SOL) Read(ctx context.Context) (string, error) {
	for {
		m, err := p.next(ctx, func(m rmcp.SOL) bool { return m.Sequence != 0 || m.Status&rmcp.SOLDeactivating != 0 })
		if err != nil {
			return "", err
		}
		if m.Status&rmcp.SOLDeactivating != 0 {
			return "", ErrDeactivated
		}
		again := m.Sequence == p.heard
		p.heard = m.Sequence
		//nolint:gosec // a packet has no more characters than its length says
		if err := p.Send(ctx, rmcp.SOL{Acked: m.Sequence, Accepted: uint8(len(m.Data))}); err != nil {
			return "", err
		}
		if !again {
			return string(m.Data), nil
		}
	}
}

// fence sends a ping and waits for its pong. Packets of serial over LAN that come before it are kept, and other
// datagrams are dropped. One that cannot be read is an error.
func (c *Client) fence(ctx context.Context, w *wait) error {
	tag, err := c.ping(ctx)
	if err != nil {
		return err
	}
	for {
		d, err := c.gather(ctx, w)
		if err != nil {
			return err
		}
		if p, ok := d.(rmcp.Pong); ok && p.Tag == tag {
			return nil
		}
	}
}

// gather returns the next datagram. A packet of serial over LAN is kept for its SOL, and the result is nil.
func (c *Client) gather(ctx context.Context, w *wait) (rmcp.Datagram, error) {
	b, err := c.next(ctx, w)
	if err != nil {
		return nil, err
	}
	d, err := rmcp.Decode(b, len(b))
	if err != nil {
		return nil, err
	}
	if serial, err := c.aside(d); serial || err != nil {
		return nil, err
	}
	return d, nil
}

// aside reports whether d is a packet of an active serial over LAN, and keeps it for that SOL if it opens.
func (c *Client) aside(d rmcp.Datagram) (bool, error) {
	packet, ok := d.(rmcp.Packet)
	if !ok || packet.Type != rmcp.PayloadSOL || c.sol[packet.SessionID] == nil {
		return false, nil
	}
	p := c.sol[packet.SessionID]
	b, err := p.s.cipher.Open(packet, &p.s.window)
	if err != nil {
		return true, err
	}
	m, err := rmcp.ParseSOL(b)
	if err != nil {
		return true, err
	}
	p.came = append(p.came, m)
	return true, nil
}
