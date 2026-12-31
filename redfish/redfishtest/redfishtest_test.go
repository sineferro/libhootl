// SPDX-License-Identifier: BSD-3-Clause

package redfishtest_test

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/encoding/jsondoc"
	"github.com/sineferro/libhootl/redfish/redfishtest"
)

func TestPath(t *testing.T) {
	t.Chdir(t.TempDir()) // the path does not depend on where a test is
	bodies := 0
	tree := os.DirFS(redfishtest.Path(redfishtest.Rackmount))
	if err := fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(name, ".json") {
			return err
		}
		body, err := os.ReadFile(redfishtest.Path(redfishtest.Rackmount + "/" + name))
		if err != nil || !jsondoc.IsObject(body) {
			t.Errorf("%s is not an object: %v", name, err)
		}
		bodies++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if bodies != 273 {
		t.Errorf("%d bodies, want 273", bodies)
	}
	for _, name := range []string{redfishtest.AccountSecurity, redfishtest.Rackmount + "/$metadata/index.xml", "LICENSE.md"} {
		if _, err := os.Stat(redfishtest.Path(name)); err != nil {
			t.Error(err)
		}
	}
	defer func() {
		if recover() == nil {
			t.Error("a name that is not there has a path")
		}
	}()
	redfishtest.Path("no-such-file")
}
