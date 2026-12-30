// SPDX-License-Identifier: BSD-3-Clause

package update_test

import (
	"flag"
	"testing"

	"github.com/sineferro/libhootl/testing/update"
)

func TestAsked(t *testing.T) {
	was := flag.Lookup("update").Value.String()
	defer flag.Set("update", was) //nolint:errcheck // it was so before
	for _, want := range []bool{true, false} {
		if err := flag.Set("update", map[bool]string{true: "true", false: "false"}[want]); err != nil {
			t.Fatal(err)
		}
		if update.Asked() != want {
			t.Errorf("with the flag at %v it says %v", want, !want)
		}
	}
}
