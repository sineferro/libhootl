// SPDX-License-Identifier: BSD-3-Clause

package unixsocket_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/net/unixsocket"
)

// Whoever reads the error knows the path that they gave, and nothing of the files that are made beside it.
func TestErrorNamesThePathThatWasGiven(t *testing.T) {
	closed := t.TempDir()
	if err := os.Chmod(closed, 0o500); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{
		"no such directory":                   filepath.Join(t.TempDir(), "none"),
		"a directory that may not be written": closed,
	} {
		t.Run(name, func(t *testing.T) {
			if dir == closed && os.Geteuid() == 0 {
				t.Skip("root may write everywhere")
			}
			path := filepath.Join(dir, "s")
			l, err := unixsocket.Listen(path)
			if err == nil {
				l.Close()
				t.Fatal("Listen made a socket")
			}
			if !strings.Contains(err.Error(), path+":") || strings.Contains(err.Error(), ".lock") {
				t.Errorf("Listen: %v", err)
			}
		})
	}
}
