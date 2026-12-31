// SPDX-License-Identifier: BSD-3-Clause

package ipmi_test

import (
	"fmt"

	"github.com/sineferro/libhootl/ipmi"
)

// A controller answers a request for the state of the chassis, and the server reads the answer.
func Example() {
	const chassisStatus, invalidCommand = 0x01, 0xc1
	controller := func(b []byte) ([]byte, error) {
		r, err := ipmi.ParseRequest(b)
		if err != nil {
			return nil, err
		}
		if r.NetFn != ipmi.NetFnChassis || r.Command != chassisStatus {
			return r.AnswerBytes(ipmi.Answer{Completion: invalidCommand}), nil
		}
		return r.AnswerBytes(ipmi.Answer{Data: []byte{0x01, 0, 0}}), nil // the power is on
	}

	r := ipmi.Request{NetFn: ipmi.NetFnChassis, Command: chassisStatus}
	b, err := controller(r.Bytes())
	if err != nil {
		fmt.Println(err)
		return
	}
	a, err := r.ParseAnswer(b)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("% x: completion %#x, power on %v\n", b, a.Completion, a.Data[0]&1 != 0)
	// Output:
	// 04 01 00 01 00 00: completion 0x0, power on true
}
