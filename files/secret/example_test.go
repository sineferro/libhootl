// SPDX-License-Identifier: BSD-3-Clause

package secret_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sineferro/libhootl/files/secret"
)

func Example() {
	dir, err := os.MkdirTemp("", "example")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "token")
	var files secret.Files
	made, err := files.OwnToken(path) // makes the file, as there is none
	if err != nil {
		fmt.Println(err)
		return
	}
	read, err := files.Token(path)
	fmt.Println(read == made, err)
	if err := os.Chmod(path, 0o644); err != nil {
		fmt.Println(err)
		return
	}
	_, err = files.Token(path)
	fmt.Println(errors.Is(err, secret.ErrOpen))
	// Output:
	// true <nil>
	// true
}
