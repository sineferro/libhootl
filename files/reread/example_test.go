// SPDX-License-Identifier: BSD-3-Clause

package reread_test

import (
	"errors"
	"fmt"

	"github.com/sineferro/libhootl/files/reread"
)

func Example() {
	greeting, failure := "hello", error(nil) // of a file, say
	v, err := reread.New(func() (string, error) { return greeting, failure }, func(err error) { fmt.Println("told:", err) })
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(v.Now())
	greeting = "good evening"
	fmt.Println(v.Now())
	greeting, failure = "", errors.New("the file is gone")
	fmt.Println(v.Now())
	// Output:
	// hello
	// good evening
	// told: the file is gone
	// good evening
}
