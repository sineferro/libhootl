// SPDX-License-Identifier: BSD-3-Clause

package texturl_test

import (
	"fmt"

	"github.com/sineferro/libhootl/redact/texturl"
)

func ExampleIn() {
	const line = `mount smb://LAB\ops:tall%2Ffence@nas.example/iso/a.iso?key=x, retry`
	for p := range texturl.In(line) {
		switch p.Kind {
		case texturl.Host:
			fmt.Println("host:", p.Value(line))
		case texturl.User, texturl.Password, texturl.Value, texturl.Unclear:
			fmt.Println("hide:", p.Value(line))
		case texturl.Segment:
			fmt.Println("look at:", p.Value(line))
		}
	}
	// Output:
	// hide: LAB\ops
	// hide: tall/fence
	// host: nas.example
	// look at: iso
	// look at: a.iso
	// hide: x,
}
