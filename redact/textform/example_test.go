// SPDX-License-Identifier: BSD-3-Clause

package textform_test

import (
	"fmt"
	"strings"

	"github.com/sineferro/libhootl/redact/textform"
)

// A line of a log is shared without the addresses in it, but for those that nobody is known by.
func ExampleIn() {
	const line = "eth0 02:00:5e:a1:b2:c3 got 10.0.0.7 from 127.0.0.1"
	var out strings.Builder
	last := 0
	for _, f := range textform.In(line, textform.Options{Invented: func(_ textform.Kind, value string) bool {
		return value == "127.0.0.1"
	}}) {
		out.WriteString(line[last:f.Start] + "...")
		last = f.End
	}
	fmt.Println(out.String() + line[last:])
	// Output:
	// eth0 ... got ... from 127.0.0.1
}
