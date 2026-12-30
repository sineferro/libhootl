// SPDX-License-Identifier: BSD-3-Clause

package validity_test

import (
	"fmt"

	"github.com/sineferro/libhootl/api/validity"
)

func Example() {
	var why validity.Reasons
	why.Raise(7, "cut-short") // event 7 says that the last run was killed

	seen := uint64(7)             // an operator reads the state of the program as of event 7
	why.Raise(8, "late")          // meanwhile event 8 comes
	fmt.Println(why.EndAll(seen)) // and the operator accepts what they have seen

	fmt.Println("valid:", len(why.Now()) == 0, why.Now(), "before:", why.Ended())
	// Output:
	// [cut-short]
	// valid: false [late] before: [cut-short]
}
