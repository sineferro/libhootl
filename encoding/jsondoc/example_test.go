// SPDX-License-Identifier: BSD-3-Clause

package jsondoc_test

import (
	"fmt"
	"slices"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

func ExampleLocate() {
	doc := []byte(`{ "Name": "fan 1",  "Reading": {"Speed": 4200} }`)
	at, err := jsondoc.Locate(doc, "/Reading/Speed")
	if err != nil {
		panic(err)
	}
	fmt.Printf("%s\n", slices.Concat(doc[:at.Start], []byte("4300"), doc[at.End:]))
	// Output: { "Name": "fan 1",  "Reading": {"Speed": 4300} }
}
