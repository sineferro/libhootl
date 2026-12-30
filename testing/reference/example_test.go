// SPDX-License-Identifier: BSD-3-Clause

package reference_test

import (
	"testing"

	"github.com/sineferro/libhootl/testing/reference"
)

type settings struct {
	// The address to listen at.
	Listen string `yaml:"listen"`
	// How many clients there may be at once.
	Clients int `yaml:"clients"`
}

// A test holds docs/reference/settings.md to the comments of a struct.
func Example() {
	_ = func(t *testing.T) {
		rows := reference.Members[settings](t, "yaml")
		reference.Matches(t, "settings.md", "# Settings\n\n| Name | Value | |\n|---|---|---|\n"+rows)
	}
}
