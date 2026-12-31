// SPDX-License-Identifier: BSD-3-Clause

package exitcode_test

import (
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
)

func Example() {
	err := exitcode.Refused.Of(errors.New("others can read the file"))
	fmt.Println(exitcode.Of(fmt.Errorf("the token: %w", err)))
	// Output: 4
}

func TestOf(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want exitcode.Code
	}{
		"no error":             {nil, 0},
		"a code for no error":  {exitcode.Usage.Of(nil), 0},
		"an error without one": {io.EOF, 5},
		"one of the program's": {exitcode.Code(10).Of(io.EOF), 10},
		"the first counts":     {exitcode.Usage.Of(exitcode.Findings.Of(io.EOF)), 1},
		"a wrong command line": {exitcode.Usagef("no %s", "red"), 2},
	} {
		if got := exitcode.Of(c.err); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	if err := exitcode.Refused.Of(io.EOF); !errors.Is(err, io.EOF) || err.Error() != "EOF" {
		t.Errorf("%v is no longer the error that it was", err)
	}
}
