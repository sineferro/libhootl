// SPDX-License-Identifier: BSD-3-Clause

package update_test

import (
	"os"
	"testing"

	"github.com/sineferro/libhootl/testing/update"
)

// A test that holds a program's help to a file, or writes the file with go test -update.
func Example() {
	_ = func(t *testing.T, help string) {
		if update.Asked() {
			if err := os.WriteFile("testdata/help.txt", []byte(help), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if was, err := os.ReadFile("testdata/help.txt"); err != nil || string(was) != help {
			t.Errorf("the help is another than in the file (%v)", err)
		}
	}
}
