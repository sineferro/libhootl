// SPDX-License-Identifier: BSD-3-Clause

package dirlock_test

import (
	"errors"
	"fmt"
	"os"

	"github.com/sineferro/libhootl/files/dirlock"
)

func Example() {
	dir, err := os.MkdirTemp("", "state")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	mine, err := dirlock.Lock(dir)
	if err != nil {
		panic(err)
	}
	defer mine.Close()

	if _, err := dirlock.Lock(dir); errors.Is(err, dirlock.ErrHeld) {
		fmt.Println("stop the other one, or give another directory")
	}
	// Output: stop the other one, or give another directory
}
