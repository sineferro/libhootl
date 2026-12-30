// SPDX-License-Identifier: BSD-3-Clause

// Package update defines the flag -update for tests that compare a result with a file. With the flag, such a test writes the file
// instead. Import this package in place of defining the flag: two packages of one test binary that both define it panic.
package update

import "flag"

var asked = flag.Bool("update", false, "write the files that the tests compare with")

// Asked reports whether the test was run with -update.
func Asked() bool { return *asked }
