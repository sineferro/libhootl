// SPDX-License-Identifier: BSD-3-Clause

package replace_test

import (
	"fmt"
	"log"

	"github.com/sineferro/libhootl/redact/replace"
)

func Example() {
	r, err := replace.New([]replace.Value{
		replace.Text("chassis.serial", "RVB2K9Q7741", "XKD4M1T0093"),
		replace.Number("nic1.mac", "02005ea1b2c3", "0a11225a3344"),
		replace.Secret("account.password", "rv-Night.Owl3"),
	}, replace.Options{})
	if err != nil {
		log.Fatal(err)
	}
	got := r.Text("GET /redfish/v1/Chassis/RVB2K9Q7741/Ports/02-00-5E-A1-B2-C3 with rv-Night.Owl3")
	fmt.Println(got.Text)
	for _, f := range got.Replaced {
		fmt.Printf("%d %s %q\n", f.Start, f.Kind, f.Form.Notation)
	}

	// Another host, from the places alone.
	f := got.Replaced[1]
	fmt.Println(got.Text[:f.Start] + f.Form.Write("0e44550a0b0c") + got.Text[f.End:])
	// Output:
	// GET /redfish/v1/Chassis/XKD4M1T0093/Ports/0A-11-22-5A-33-44 with <redacted:13>
	// 24 chassis.serial ""
	// 42 nic1.mac "AA-AA-AA-AA-AA-AA"
	// 65 account.password ""
	// GET /redfish/v1/Chassis/XKD4M1T0093/Ports/0E-44-55-0A-0B-0C with <redacted:13>
}
