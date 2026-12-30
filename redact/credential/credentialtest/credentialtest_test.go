// SPDX-License-Identifier: BSD-3-Clause

package credentialtest_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/redact/credential"
	"github.com/sineferro/libhootl/redact/credential/credentialtest"
)

func Example() {
	_ = func(t *testing.T) {
		before := credentialtest.Keys()
		credential.NewKey("password", []byte("salt")) // the code under test
		if n := credentialtest.Keys() - before; n != 0 {
			t.Errorf("it made %d keys, and needs none", n)
		}
	}
}

// The package stops a program that is not a test.
func TestProgramPanics(t *testing.T) {
	file := filepath.Join(t.TempDir(), "main.go")
	const text = "package main\n\nimport _ \"github.com/sineferro/libhootl/redact/credential/credentialtest\"\n\nfunc main() {}\n"
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "go", "run", file).CombinedOutput() //nolint:gosec // the test wrote it
	if err == nil || !strings.Contains(string(out), "is for tests alone") {
		t.Errorf("%v: %s", err, out)
	}
}
