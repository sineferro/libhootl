// SPDX-License-Identifier: BSD-3-Clause

package wholefile

import (
	"errors"
	"os"
)

// atOnce is nothing here: the files of a browser are in memory, and no open waits.
const atOnce = 0

// lock fails, as it does on a file system without locks.
func lock(*os.File) error { return errors.ErrUnsupported }
