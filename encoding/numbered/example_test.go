// SPDX-License-Identifier: BSD-3-Clause

package numbered_test

import (
	"fmt"
	"strings"

	"github.com/sineferro/libhootl/encoding/numbered"
)

func ExampleExpand() {
	names, err := numbered.Expand("node-{1..3,8}", 100)
	fmt.Println(names, err)
	// Output: [node-1 node-2 node-3 node-8] <nil>
}

// The braces alone stand for the numbers. A text with several ranges is read from the first on, each with what is left of the
// bound.
func ExampleExpand_several() {
	before, rest, _ := strings.Cut("r{1..2}/n{7..8}", "{")
	first, after, _ := strings.Cut(rest, "}")
	numbers, err := numbered.Expand("{"+first+"}", 100)
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, n := range numbers {
		names, err := numbered.Expand(before+n+after, 100/len(numbers))
		fmt.Println(n, names, err)
	}
	// Output:
	// 1 [r1/n7 r1/n8] <nil>
	// 2 [r2/n7 r2/n8] <nil>
}
