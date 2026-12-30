// SPDX-License-Identifier: BSD-3-Clause

package repocheck_test

import (
	"fmt"
	"testing"

	"github.com/sineferro/libhootl/testing/repocheck"
)

// A test at the root of a repository, with a table of its own.
func Example() {
	layers := repocheck.Layers{
		May: map[string][]string{
			".":     {"serve", "github.com/spf13/cobra"},
			"serve": {"store", "net/http/..."},
			"store": {},
		},
		Guarded: []string{"net/http", "github.com/spf13/cobra"},
	}
	_ = func(t *testing.T) {
		r := repocheck.Open(t, ".", "third_party")
		r.SPDX(t, "BSD-3-Clause")
		r.Links(t)
		r.Reached(t)
		r.Plain(t)
		r.Wrapped(t, 130, "docs/reference/cli.md")
		r.Layers(t, layers)
	}
	fmt.Println(len(layers.May), "packages have a place")
	// Output: 3 packages have a place
}
