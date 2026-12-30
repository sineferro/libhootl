// SPDX-License-Identifier: BSD-3-Clause

package rmcp_test

import (
	"fmt"

	"github.com/sineferro/libhootl/net/rmcp"
)

// A console asks who is there, and a managed system that has the datagram answers.
func Example() {
	asked, err := rmcp.Encode(rmcp.Ping{Tag: 7})
	if err != nil {
		fmt.Println(err)
		return
	}
	d, err := rmcp.Decode(asked, 1<<10)
	if err != nil {
		fmt.Println(err)
		return
	}
	switch d := d.(type) {
	case rmcp.Ping:
		answer, err := rmcp.Encode(rmcp.Pong{Tag: d.Tag, Enterprise: rmcp.ASFEnterprise, Entities: rmcp.EntitiesIPMI})
		fmt.Printf("% x, %v\n", answer, err)
	case rmcp.Packet:
		fmt.Println("a packet of the session", d.SessionID)
	}
	// Output:
	// 06 00 ff 06 00 00 11 be 40 07 00 10 00 00 11 be 00 00 00 00 81 00 00 00 00 00 00 00, <nil>
}

// The payload of a packet is a message: a request for the device ID here.
func ExampleMessage() {
	b, err := rmcp.Message{To: 0x20, From: 0x81, NetFn: 0x06, Command: 0x01}.MarshalBinary()
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("% x\n", b)
	m, err := rmcp.ParseMessage(b)
	fmt.Println(m.NetFn, m.Command, err)
	b[0]++
	_, err = rmcp.ParseMessage(b)
	fmt.Println(err)
	// Output:
	// 20 18 c8 81 00 01 7e
	// 6 1 <nil>
	// rmcp: malformed: checksum
}
