// SPDX-License-Identifier: BSD-3-Clause

package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type module struct {
	Path, Version, Dir string
}

// Licenses returns the licences and notices of what a package in dir is built from: those of its own module, of the other
// modules by their paths, and of Go.
func Licenses(ctx context.Context, goCommand, dir, pkg string) ([]byte, error) {
	out, err := run(ctx, dir, goCommand, "list", "-deps", "-json=Dir,DepOnly,EmbedFiles,Module", "--", pkg)
	if err != nil {
		return nil, err
	}
	var own module
	places := map[module]map[string]bool{} // the directories of each module that may have a licence
	for packages := json.NewDecoder(strings.NewReader(out)); ; {
		var p struct {
			Dir        string
			DepOnly    bool
			EmbedFiles []string
			Module     *module
		}
		if err := packages.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		if p.Module == nil { // of the standard library
			continue
		}
		if p.Module.Dir == "" {
			return nil, fmt.Errorf("go gives no directory for %s, as when there is a vendor directory: set GOFLAGS=-mod=readonly",
				p.Module.Path)
		}
		if !p.DepOnly {
			own = *p.Module
		}
		if places[*p.Module] == nil {
			places[*p.Module] = map[string]bool{}
		}
		// Data that a module takes from elsewhere has its licence beside it.
		for _, file := range append(p.EmbedFiles, "itself") {
			at := filepath.Dir(filepath.Join(p.Dir, file))
			for ; at != p.Module.Dir && strings.HasPrefix(at, p.Module.Dir); at = filepath.Dir(at) {
				places[*p.Module][at] = true
			}
		}
		places[*p.Module][p.Module.Dir] = true
	}
	if own.Path == "" {
		return nil, fmt.Errorf("%s is in no module", pkg)
	}
	others := make([]module, 0, len(places))
	for m := range places {
		if m != own {
			others = append(others, m)
		}
	}
	slices.SortFunc(others, func(a, b module) int { return strings.Compare(a.Path, b.Path) })
	var text bytes.Buffer
	for _, m := range append([]module{own}, others...) {
		name := m.Path + " " + m.Version
		if m == own {
			name = m.Path
		}
		if err := write(&text, name, m.Dir, places[m]); err != nil {
			return nil, err
		}
	}
	root, err := run(ctx, dir, goCommand, "env", "GOROOT")
	if err != nil {
		return nil, err
	}
	// Some distributions keep Go's licence in a place of its own.
	elsewhere, _ := filepath.Glob("/usr/share/doc/golang*")
	for _, at := range append([]string{root, "/usr/share/licenses/go"}, elsewhere...) {
		if _, err := os.Stat(filepath.Join(at, "LICENSE")); err == nil {
			err := write(&text, "Go", at, map[string]bool{at: true})
			return text.Bytes(), err
		}
	}
	return nil, fmt.Errorf("the licence of Go is neither in %s nor below /usr/share", root)
}

var kinds = []string{"LICENSE", "LICENCE", "NOTICE", "COPYING", "PATENTS"}

func write(to *bytes.Buffer, name, root string, dirs map[string]bool) error {
	sorted := make([]string, 0, len(dirs))
	for dir := range dirs {
		sorted = append(sorted, dir)
	}
	slices.Sort(sorted)
	found := false
	for _, dir := range sorted {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, kind := range kinds {
			for _, e := range entries {
				file := filepath.Join(dir, e.Name())
				if !strings.HasPrefix(e.Name(), kind) || strings.HasSuffix(file, ".go") {
					continue
				}
				if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
					continue
				}
				text, err := os.ReadFile(file)
				if err != nil {
					return err
				}
				relative, err := filepath.Rel(root, file)
				if err != nil {
					return err
				}
				fmt.Fprintf(to, "==== %s: %s\n\n%s\n\n", name, relative, bytes.TrimRight(text, "\n"))
				found = true
			}
		}
	}
	if !found {
		return fmt.Errorf("%s has no licence in %s, so a program that links it may not be given away", name, root)
	}
	return nil
}
