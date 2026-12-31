// SPDX-License-Identifier: BSD-3-Clause

package release

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Check returns everything that is wrong with a built program, or nil. list is the file with the modules that it links.
func Check(ctx context.Context, program, version, list string) error {
	if version == "" {
		return fmt.Errorf("the version to look for is empty: give what was stamped into %s", program)
	}
	allowed, err := modules(list)
	if err != nil {
		return err
	}
	// A program for another system cannot be asked for its version, so that is looked for in the bytes.
	data, err := os.ReadFile(program)
	if err != nil {
		return err
	}
	info, err := buildinfo.Read(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%s: %w", program, err)
	}
	built := map[string]string{}
	for _, s := range info.Settings {
		built[s.Key] = s.Value
	}
	if built["GOOS"] == "" {
		return fmt.Errorf("%s has no build settings, so nothing of it can be checked", program)
	}
	// What Go records of the build may have the version too, in the linker's flags or in the commit, and says nothing of what the
	// program has. The first line of String is not in the program.
	_, recorded, _ := strings.Cut(info.String(), "\n")
	if !bytes.Contains(data, []byte(recorded)) {
		return fmt.Errorf("%s records its build in a form that is not known here, so its version cannot be looked for", program)
	}
	data = bytes.ReplaceAll(data, []byte(recorded), nil)
	var wrong []error
	no := func(format string, a ...any) { wrong = append(wrong, fmt.Errorf(format, a...)) }
	if tags := built["-tags"]; tags != "" {
		no("%s was built with the tags %s", program, tags)
	}
	if built["CGO_ENABLED"] != "0" {
		no("%s was built with cgo, so it needs the libraries of the computer that built it", program)
	}
	linked := map[string]bool{}
	for _, m := range info.Deps {
		linked[m.Path] = true
		switch {
		case m.Replace != nil:
			no("%s links %s, which is replaced by %s", program, m.Path, m.Replace.Path)
		case m.Version == "(devel)":
			no("%s links %s from a workspace, and not from a release: build it with GOWORK=off", program, m.Path)
		}
		if !slices.Contains(allowed, m.Path) {
			no("%s links %s, which %s does not list: look at its licence and add the line, or stop using it",
				program, m.Path, list)
		}
	}
	for _, path := range allowed {
		if !linked[path] {
			no("%s lists %s, which %s does not link: the line is stale, so remove it", list, path, program)
		}
	}
	switch {
	case !bytes.Contains(data, []byte(version)):
		no("%s does not hold the version %s: look at the name in -X, as the linker says nothing if there is no such variable",
			program, version)
	case bytes.Contains(data, []byte(version+"-dirty")):
		no("%s holds the version %s-dirty", program, version)
	case built["GOOS"] == runtime.GOOS && built["GOARCH"] == runtime.GOARCH:
		if err := says(ctx, program, version); err != nil {
			wrong = append(wrong, err)
		}
	}
	return errors.Join(wrong...)
}

func says(ctx context.Context, program, version string) error {
	path, err := filepath.Abs(program) // a name alone would be looked for in PATH
	if err != nil {
		return err
	}
	out, err := run(ctx, "", path, "--version")
	if err != nil {
		return err
	}
	// What the program is built with may follow on lines of its own.
	if first, _, _ := strings.Cut(out, "\n"); first != version {
		return fmt.Errorf("%s prints the version %s, want %s", program, first, version)
	}
	return nil
}

func modules(list string) ([]string, error) {
	text, err := os.ReadFile(list)
	if err != nil {
		return nil, err
	}
	var all []string
	for line := range strings.Lines(string(text)) {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			all = append(all, line)
		}
	}
	return all, nil
}
