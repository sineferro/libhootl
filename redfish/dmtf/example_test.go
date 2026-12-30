// SPDX-License-Identifier: BSD-3-Clause

package dmtf_test

import (
	"fmt"

	"github.com/sineferro/libhootl/redfish/dmtf"
)

func Example() {
	const system = "#ComputerSystem.v1_20_0.ComputerSystem"
	for _, property := range []string{"/SerialNumber", "/AssetTag", "/Lamp"} {
		readOnly, known := dmtf.ReadOnly(system, property)
		fmt.Println(property, "read-only:", readOnly, "known:", known)
	}
	m, _ := dmtf.BaseMessage("PropertyUnknown")
	fmt.Println(m.Fill("Lamp"))
	// Output:
	// /SerialNumber read-only: true known: true
	// /AssetTag read-only: false known: true
	// /Lamp read-only: false known: false
	// The property 'Lamp' is not in the list of valid properties for the resource.
}
