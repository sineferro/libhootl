// SPDX-License-Identifier: BSD-3-Clause

package unixsocket_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sineferro/libhootl/net/unixsocket"
)

func Example() {
	dir, err := os.MkdirTemp("/tmp", "example")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "api.sock")

	l, err := unixsocket.Listen(path)
	if err != nil {
		panic(err)
	}
	defer l.Close()

	if _, err := unixsocket.Listen(path); errors.Is(err, unixsocket.ErrHeld) {
		fmt.Println("the first has it still")
	}
	// Output: the first has it still
}
