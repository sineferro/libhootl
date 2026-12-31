// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
)

func TestTheCommandLine(t *testing.T) {
	for line, want := range map[string]struct {
		code exitcode.Code
		says string
	}{
		"licenses --dir ../.. ./cmd/release": {exitcode.Done, "==== github.com/sineferro/libhootl: LICENSE\n"},
		"licenses --dir ../.. ./cmd/none":    {exitcode.Findings, "go list"},
		"licenses":                           {exitcode.Usage, "accepts 1 arg"},
		"licenses --dir= .":                  {exitcode.Usage, "--dir is given and empty"},
		"check main.go v1":                   {exitcode.Usage, "scripts/release-modules.txt: no such file"},
		"check --modules main.go none v1":    {exitcode.Usage, "none: no such file"},
		"check --modules main.go main.go v1": {exitcode.Findings, "main.go: "},
		"check --modules main.go main.go":    {exitcode.Usage, "accepts 2 arg"},
		"check --modules= main.go v1":        {exitcode.Usage, "--modules is given and empty"},
	} {
		var out bytes.Buffer
		got := program.Run(t.Context(), root(), strings.Fields(line), &out, &out)
		if got != want.code || !strings.Contains(out.String(), want.says) {
			t.Errorf("release %s: exit code %d, want %d with %q:\n%.300s", line, got, want.code, want.says, &out)
		}
	}
}

// GO names the go command, as in the makefiles.
func TestTheGoCommand(t *testing.T) {
	t.Setenv("GO", "/none/go")
	var out bytes.Buffer
	if code := program.Run(t.Context(), root(), []string{"licenses", "."}, &out, &out); code == exitcode.Done {
		t.Error("it did not run the command that GO names")
	}
}
