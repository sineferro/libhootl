// SPDX-License-Identifier: BSD-3-Clause

package credential_test

import (
	"fmt"

	"github.com/sineferro/libhootl/redact/credential"
)

func ExampleScrub() {
	var s credential.Scrub
	s.Add("pass/word 1")
	fmt.Println(s.String(`login with pass/word 1`))
	fmt.Println(s.String(`GET /login?p=pass%2Fword+1`))
	// Output:
	// login with <redacted:11>
	// GET /login?p=<redacted:13>
}

func ExampleHeader() {
	for _, name := range []string{"authorization", "Content-Type", "X-Site-Key"} {
		fmt.Println(name, credential.Header(name, []string{"X-Site-Key"}))
	}
	// Output:
	// authorization true
	// Content-Type false
	// X-Site-Key true
}
