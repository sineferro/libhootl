// SPDX-License-Identifier: BSD-3-Clause

package isolate

import (
	"encoding/binary"
	"net/netip"
	"os"
	"sync/atomic"
)

var (
	drawn atomic.Uint32
	pid   = uint32(os.Getpid()) //nolint:gosec // it only spreads the addresses, so that no wrap does harm
)

// Loopback returns an address to listen at, with port 0. No other listener has the same host: none in this process, and hardly
// ever one in another process, as there are many thousands of hosts. So a test can close its port and open it again, and nobody
// takes it in between. At 127.0.0.1, another test or an outgoing connection could take it. Only Linux has such hosts. On other
// systems the host is 127.0.0.1.
func Loopback() string {
	for {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], 127<<24|(pid*1021+drawn.Add(1))&0xffffff)
		// The first and the last of a network are no hosts to some programs.
		if a := netip.AddrFrom4(b); b[3] != 0 && b[3] != 255 && a != netip.AddrFrom4([4]byte{127, 0, 0, 1}) {
			return a.String() + ":0"
		}
	}
}
