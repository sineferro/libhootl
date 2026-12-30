// SPDX-License-Identifier: BSD-3-Clause

package wholefile_test

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sineferro/libhootl/files/wholefile"
)

func Example() {
	dir, err := os.MkdirTemp("", "")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	state := filepath.Join(dir, "power.json")
	for _, power := range []string{"on", "off"} {
		err := wholefile.Replace(state, func(f *os.File) error { return json.MarshalWrite(f, power) })
		if err != nil {
			panic(err)
		}
	}
	b, err := os.ReadFile(state)
	fmt.Println(string(b), err)
	// Output: "off" <nil>
}
