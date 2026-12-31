// SPDX-License-Identifier: BSD-3-Clause

package iblink_test

import (
	"fmt"

	"github.com/sineferro/libhootl/net/iblink"
)

// A card asks to be let in, and then sends a packet that it has built in place.
func Example() {
	const card = 0x0200000000000001
	send := func(datagram []byte) {
		p, err := iblink.Parse(datagram)
		switch {
		case err != nil:
			fmt.Println(err)
		case p.Command == iblink.Connect:
			fmt.Printf("%016x asks to be let in\n", p.Sender)
		case p.Command == 0:
			fmt.Printf("%d bytes for the queue pair %d of LID %d\n", iblink.Counted(datagram), p.Pair, p.To)
		}
	}
	send(iblink.Link(iblink.Connect, card))

	const transport, payload = 12, 1024
	b := make([]byte, iblink.Room+transport+payload, iblink.Room+transport+payload+iblink.Behind)
	b[iblink.Room+7] = 18 // the last byte of the queue pair, in the base transport header
	send(iblink.Wrap(b, iblink.Local{To: 7, From: 9}, nil, card))
	// Output:
	// 0200000000000001 asks to be let in
	// 1048 bytes for the queue pair 18 of LID 7
}
