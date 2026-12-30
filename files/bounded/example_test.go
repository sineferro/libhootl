// SPDX-License-Identifier: BSD-3-Clause

package bounded_test

import (
	"errors"
	"fmt"
	"strings"

	"github.com/sineferro/libhootl/files/bounded"
)

func Example() {
	answer := strings.NewReader(`{"PowerState": "On"}`)
	_, err := bounded.Read(answer, 10)
	fmt.Println(err, errors.Is(err, bounded.ErrTooLong))

	_, err = bounded.File("/dev/zero", 10)
	fmt.Println(err)
	// Output:
	// too long: the limit is 10 bytes true
	// open /dev/zero: not a regular file
}
