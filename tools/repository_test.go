// SPDX-License-Identifier: BSD-3-Clause

package tools_test

import (
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/testing/repocheck"
)

const library = "github.com/sineferro/libhootl/"

// layers has what each package may import. Of the library that is never what is internal there: Go would allow it, but the two
// modules have versions of their own.
var layers = repocheck.Layers{
	May: map[string][]string{
		"fdt":   {"internal/tool", library + "cli/exitcode", library + "cli/program", library + "firmware/fdt"},
		"fit":   {"internal/tool", library + "cli/program", library + "firmware/fdt"},
		"flash": {"internal/tool", library + "cli/exitcode", library + "cli/program"},
		"initrd": {"internal/tool", library + "cli/exitcode", library + "cli/program", library + "encoding/cpio",
			library + "files/bounded"},
		"imgfs":         {"internal/tool", library + "cli/exitcode", library + "cli/program"},
		"internal/coff": {},
		"internal/scan": {},
		"internal/tool": {"internal/scan", library + "cli/exitcode", library + "cli/program", library + "files/bounded",
			library + "files/wholefile", library + "firmware/fdt"},
		"internal/tooltest": {library + "cli/exitcode", library + "cli/program", "testing"},
		"jed":               {"internal/tool", library + "cli/program"},
		"kernel":            {"internal/scan", "internal/tool", library + "cli/exitcode", library + "cli/program"},
		"pe":                {"internal/coff", "internal/scan", "internal/tool", library + "cli/program"},
		"survey": {"internal/coff", "internal/scan", "internal/tool", library + "cli/exitcode", library + "cli/program",
			library + "encoding/cpio", library + "firmware/fdt"},
		"ubootenv": {"internal/tool", library + "cli/exitcode", library + "cli/program", library + "firmware/ubootenv"},
		"uefi":     {"internal/scan", "internal/tool", library + "cli/exitcode", library + "cli/program"},
	},
	Guarded:  []string{"github.com/sineferro", "testing"},
	ForTests: []string{"internal/tooltest"},
}

func TestRepository(t *testing.T) {
	r := repocheck.Open(t, ".")
	r.SPDX(t, "BSD-3-Clause")
	r.Links(t)
	r.Plain(t)
	r.Wrapped(t, 130)
	r.Layers(t, layers)
	for from, may := range layers.May {
		for _, one := range may {
			if strings.HasPrefix(one, library) && strings.Contains(one, "internal") {
				t.Errorf("%s may import %s, which is internal to another module", from, one)
			}
		}
	}
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`(?m)^\s*(replace|exclude)\b`).Match(mod) {
		t.Error("go.mod replaces or excludes a module, so go install of a version of this module would fail")
	}
	names := regexp.MustCompile(`(?m)^\s*(?:replace )?github\.com/sineferro/libhootl (v\S+)`)
	work, err := os.ReadFile("go.work")
	if err != nil {
		t.Fatal(err)
	}
	in, here := names.FindSubmatch(mod), names.FindSubmatch(work)
	if in == nil || here == nil || string(in[1]) != string(here[1]) {
		t.Errorf("go.mod names the library as %q and go.work as %q, so before its release nothing would build", in, here)
	}
}

// The README has a row for each module that a program links, with its licence, which somebody looked at.
func TestModules(t *testing.T) {
	page, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string][]string{}
	rows := regexp.MustCompile("(?m)^\\| `([^`]+\\.[^`]+)` \\| [^|]+ \\| ([^|]+) \\|$")
	for _, row := range rows.FindAllStringSubmatch(string(page), -1) {
		for _, program := range strings.Split(strings.TrimSpace(row[2]), ", ") {
			program = strings.Trim(program, "`")
			listed[program] = append(listed[program], row[1])
		}
	}
	for dir := range layers.May {
		if strings.Contains(dir, "/") {
			continue
		}
		// For one system, as a few modules are for some systems only.
		cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-f", "{{with .Module}}{{.Path}}{{end}}", "./"+dir)
		cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		links := strings.Fields(string(out))
		links = slices.DeleteFunc(links, func(m string) bool { return m == path.Dir(library+"x") || m == library+"tools" })
		slices.Sort(links)
		links = slices.Compact(links)
		slices.Sort(listed[dir])
		if !slices.Equal(links, listed[dir]) {
			t.Errorf("%s links %v, and README.md lists %v", dir, links, listed[dir])
		}
		delete(listed, dir)
	}
	for program := range listed {
		t.Errorf("README.md lists modules of %s, which is no program", program)
	}
}

// The sessions of the README do what it shows. Those of one program run in one directory, one after the other.
func TestSessions(t *testing.T) {
	page, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./...").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("LC_ALL", "C")
	block := regexp.MustCompile("(?ms)^```\n(\\$ .*?)^```$")
	ran := map[string]bool{}
	for _, section := range strings.Split(string(page), "\n## ")[1:] {
		program, _, _ := strings.Cut(section, "\n")
		sessions := block.FindAllStringSubmatch(section, -1)
		if len(sessions) == 0 {
			continue
		}
		ran[program] = true
		t.Run(program, func(t *testing.T) {
			needs := regexp.MustCompile("(?m)^It needs `(.+)` to make the image\\.$").FindStringSubmatch(section)
			if needs != nil {
				if _, err := exec.LookPath(needs[1]); err != nil {
					t.Skipf("there is no %s here", needs[1])
				}
			}
			dir := t.TempDir()
			for _, session := range sessions {
				for _, one := range strings.Split("\n"+session[1], "\n$ ")[1:] {
					line, want, _ := strings.Cut(strings.ReplaceAll(one, "\\\n", "\\\x00"), "\n")
					line = strings.ReplaceAll(line, "\x00", "\n")
					cmd := exec.CommandContext(t.Context(), "bash", "-c", line)
					cmd.Dir = dir
					out, _ := cmd.CombinedOutput() // a session may show a refusal
					if strings.TrimSuffix(string(out), "\n") != strings.TrimSuffix(want, "\n") {
						t.Fatalf("$ %s\nprints:\n%s\nand README.md shows:\n%s", line, out, want)
					}
				}
			}
		})
	}
	for dir := range layers.May {
		if !strings.Contains(dir, "/") && !ran[dir] {
			t.Errorf("README.md has no session of %s", dir)
		}
	}
}
