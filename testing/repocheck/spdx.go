// SPDX-License-Identifier: BSD-3-Clause

package repocheck

import (
	"bytes"
	"path"
	"regexp"
	"strings"
	"testing"
)

var (
	generated = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.$`)
	clause    = regexp.MustCompile(`(?m)^package `)
)

// SPDX checks that every source file names the license: Go and C files in the first line, and scripts in the first line or the
// one after the interpreter. A script is a file that ends in .sh or .py, or a file without an extension that names an
// interpreter. A generated Go file may have the line anywhere before its package clause.
func (r *Repo) SPDX(t testing.TB, license string) {
	t.Helper()
	seen := 0
	for _, name := range r.ours() {
		comment := ""
		switch path.Ext(name) {
		case ".go", ".c", ".h":
			comment = "//"
		case ".sh", ".py", "":
			comment = "#"
		default:
			continue
		}
		text := r.read(t, name)
		script := bytes.HasPrefix(text, []byte("#!"))
		if path.Ext(name) == "" && !script {
			continue
		}
		seen++
		want, line, rest := comment+" SPDX-License-Identifier: "+license, 1, string(text)
		if script {
			line = 2
			_, rest, _ = strings.Cut(rest, "\n")
		}
		if first, _, _ := strings.Cut(rest, "\n"); first == want || wrote(text, want) {
			continue
		}
		t.Errorf("%s:%d: the line is not %q", name, line, want)
	}
	if seen == 0 {
		t.Error("there is no source whose license could be checked")
	}
}

// wrote says whether a program wrote this file of Go and has the line in its head.
func wrote(text []byte, line string) bool {
	at := clause.FindIndex(text)
	if at == nil {
		return false
	}
	head := text[:at[0]]
	return generated.Match(head) && bytes.Contains(append([]byte("\n"), head...), []byte("\n"+line+"\n"))
}
