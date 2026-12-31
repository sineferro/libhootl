// SPDX-License-Identifier: BSD-3-Clause

package jsonwalk_test

import (
	"errors"
	"fmt"

	"github.com/sineferro/libhootl/encoding/jsonwalk"
)

func Example() {
	read := func(text string) (name string, sizes []int, err error) {
		w := jsonwalk.New([]byte(text))
		err = w.Object(map[string]func() error{
			"name": func() (err error) { name, err = w.Text(20); return err },
			"sizes": func() error {
				return w.Elements(3, func() error {
					n, err := w.Int(4)
					sizes = append(sizes, n)
					return err
				})
			},
		})
		return name, sizes, errors.Join(err, w.End())
	}
	fmt.Println(read(`{"name": "disk", "sizes": [1, 20]}`))
	_, _, err := read(`{"name": "a name that is far too long", "sizes": []}`)
	fmt.Println(errors.Is(err, jsonwalk.ErrBound))
	// Output:
	// disk [1 20] <nil>
	// true
}
