// SPDX-License-Identifier: BSD-3-Clause

package snmp

import (
	"context"
	"net"
)

// Serve answers what arrives at c, one request at a time, until ctx ends, and then returns nil. What arrives meanwhile waits
// in the socket, and the system drops what is over. Serve closes c. An address that other computers reach is the caller's
// decision: communities are sent as plain text.
func (a *Agent) Serve(ctx context.Context, c net.PacketConn) error {
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	// One byte more than a request may have, so that a longer one is known as such.
	b := make([]byte, maxDatagram+1)
	for {
		n, from, err := c.ReadFrom(b)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if answer := a.Answer(b[:n]); answer != nil {
			// An answer that cannot be sent concerns one client, which asks again.
			_, _ = c.WriteTo(answer, from)
		}
	}
}
