// SPDX-License-Identifier: BSD-3-Clause

package textset_test

import (
	"fmt"

	"github.com/sineferro/libhootl/redact/textset"
)

func ExampleSet_Each() {
	names := []string{"db", "db-7"}
	textset.New(names, true).Each("dbus: DB-7 is up", true, func(at, n, text int) bool {
		fmt.Println(at, n, names[text])
		return false // the longest is enough
	})
	// Output: 6 4 db-7
}
