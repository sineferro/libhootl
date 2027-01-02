// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/files/bounded"
)

// maxProc is the most bytes of a file of the kernel that is read here.
const maxProc = 64 << 10

// memoryKills returns how many processes of this process's cgroup the kernel has ended for lack of memory, 0 if that is not
// known, as without cgroup version 2.
func memoryKills() uint64 { return killsIn(os.DirFS("/")) }

func killsIn(root fs.FS) uint64 {
	text := func(name string) string {
		f, err := root.Open(name)
		if err != nil {
			return ""
		}
		defer f.Close()
		b, err := bounded.Read(f, maxProc)
		if err != nil {
			return ""
		}
		return string(b)
	}
	for line := range strings.Lines(text("proc/self/cgroup")) {
		group, is := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "0::")
		if !is {
			continue
		}
		for line := range strings.Lines(text(path.Join("sys/fs/cgroup", group, "memory.events.local"))) {
			if count, is := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "oom_kill "); is {
				n, _ := strconv.ParseUint(count, 10, 64)
				return n
			}
		}
	}
	return 0
}
