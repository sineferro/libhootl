// SPDX-License-Identifier: BSD-3-Clause

package sealed_test

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/sineferro/libhootl/files/sealed"
)

func Example() {
	dir, err := os.MkdirTemp("", "")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	kept := sealed.Format{Program: "lamp", Kind: "Kept", Version: 1, Most: 1 << 20}
	path := filepath.Join(dir, "kept")

	_, err = kept.Read(path)
	fmt.Println("the first run:", errors.Is(err, fs.ErrNotExist))

	if err := kept.Replace(path, func() ([]byte, error) { return json.Marshal(map[string]bool{"on": true}) }); err != nil {
		panic(err)
	}
	b, err := kept.Read(path)
	fmt.Println("the next:", string(b), err)

	kept.Version = 2
	_, err = kept.Read(path)
	fmt.Println("a later release:", errors.Is(err, sealed.ErrVersion))
	// Output:
	// the first run: true
	// the next: {"on":true} <nil>
	// a later release: true
}
