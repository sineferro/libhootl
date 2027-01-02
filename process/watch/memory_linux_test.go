// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"testing"
	"testing/fstest"
)

func TestMemoryKills(t *testing.T) {
	for _, c := range []struct {
		cgroup, events string
		want           uint64
	}{
		{"0::/a/b\n", "low 0\noom_kill 4\noom_group_kill 1\n", 4},
		{"1:memory:/a/b\n", "oom_kill 4\n", 0},
		{"0::/other\n", "oom_kill 4\n", 0},
	} {
		root := fstest.MapFS{"proc/self/cgroup": {Data: []byte(c.cgroup)},
			"sys/fs/cgroup/a/b/memory.events.local": {Data: []byte(c.events)}}
		if got := killsIn(root); got != c.want {
			t.Errorf("%q, %q: %d, want %d", c.cgroup, c.events, got, c.want)
		}
	}
}
