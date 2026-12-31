// SPDX-License-Identifier: BSD-3-Clause

package textpair_test

import (
	"fmt"

	"github.com/sineferro/libhootl/redact/credential"
	"github.com/sineferro/libhootl/redact/textpair"
)

func ExampleIn() {
	secret := func(name string) bool { return credential.Named(credential.Field, name) }
	all := func(textpair.Pair) bool { return true }
	for _, p := range textpair.In("mounted with user=ops,password=tall fence, mode=ro", []string{"pass", "token"}, secret, all) {
		fmt.Printf("%s: %q\n", p.Name, p.Value)
	}
	// Output: password: "tall fence"
}
