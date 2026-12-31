// SPDX-License-Identifier: BSD-3-Clause

package yamlfile_test

import (
	"errors"
	"fmt"
	"strings"

	"github.com/sineferro/libhootl/files/yamlfile"
)

func Example() {
	head := yamlfile.Head{Version: "garden/v1", Kind: "Bed"}
	form := errors.New("no bed")
	for _, text := range []string{
		"apiVersion: garden/v1\nkind: Bed\nplants: [leek, chard]\n",
		"apiVersion: garden/v1\nkind: Bed\nplant: [leek]\n",
	} {
		var bed struct {
			Version string   `yaml:"apiVersion"`
			Kind    string   `yaml:"kind"`
			Plants  []string `yaml:"plants"`
		}
		if err := yamlfile.Read(strings.NewReader(text), 1<<16, head, form, &bed); err != nil {
			fmt.Println(yamlfile.At("bed.yaml", err))
			continue
		}
		fmt.Println(bed.Plants)
	}
	// Output:
	// [leek chard]
	// bed.yaml has an unknown field: line 3: /plant: the valid keys are apiVersion, kind, plants
}
