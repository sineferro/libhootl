// SPDX-License-Identifier: BSD-3-Clause

// Command generate writes the data files of package dmtf from a release of DMTF's Redfish publications. Run it by hand when DMTF
// has a new release:
//
//  1. Download https://github.com/DMTF/Redfish-Publications/archive/refs/tags/<release>.tar.gz and unpack it.
//  2. go run ./redfish/dmtf/internal/generate <release> <unpacked directory> redfish/dmtf
//  3. Put the release, the commit and the SHA-256 of the archive into redfish/dmtf/SOURCE.
//
// It reads the directories json-schema and registries, and never uses the network.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// maxDepth is how deep objects may be in a schema. No schema of DMTF goes near it.
const maxDepth = 8

var (
	schemaFile = regexp.MustCompile(`^([A-Za-z0-9]+)\.v([0-9]+)_([0-9]+)_([0-9]+)\.json$`)
	registry   = regexp.MustCompile(`^([A-Za-z]+)\.([0-9]+)\.([0-9]+)\.([0-9]+)\.json$`)
	refForm    = regexp.MustCompile(`^(?:https?://redfish\.dmtf\.org/schemas/(swordfish/)?v1/([A-Za-z0-9_.-]+\.json))?` +
		`#/definitions/([A-Za-z0-9_]+)$`)
)

type object = map[string]any

// version is the version of a schema: major, minor and errata.
type version [3]int

func (v version) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

// versioned splits the name of a file into what it is about and its version.
func versioned(form *regexp.Regexp, file string) (name string, v version, ok bool) {
	m := form.FindStringSubmatch(file)
	if m == nil {
		return "", v, false
	}
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+2])
	}
	return m[1], v, true
}

// schemas has the JSON documents of a directory by file name.
type schemas map[string]object

func read(dir string) (schemas, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s has no JSON files", dir)
	}
	out := schemas{}
	for _, f := range files {
		data, err := os.ReadFile(f) //nolint:gosec // the files are those of the directory that the user names
		if err != nil {
			return nil, err
		}
		var doc object
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		out[filepath.Base(f)] = doc
	}
	return out, nil
}

// names returns all names of properties, and the values of enums that are not also the name of a property. It leaves out values
// with a blank in them, because they are not single words.
func (s schemas) names() ([]string, error) {
	properties, values := map[string]bool{}, map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case object:
			props, _ := v["properties"].(object)
			for name := range props {
				properties[name] = true
			}
			enum, _ := v["enum"].([]any)
			for _, e := range enum {
				if e, ok := e.(string); ok && printable(e) {
					values[e] = true
				}
			}
			for _, inner := range v {
				walk(inner)
			}
		case []any:
			for _, inner := range v {
				walk(inner)
			}
		}
	}
	for _, doc := range s {
		walk(doc)
	}
	var lines []string
	for name := range properties {
		if !printable(name) || name[0] == '=' {
			return nil, errors.New("the name of a property would break the file")
		}
		lines = append(lines, name)
	}
	slices.Sort(lines)
	var more []string
	for v := range values {
		if !properties[v] {
			more = append(more, "="+v)
		}
	}
	slices.Sort(more)
	return append(lines, more...), nil
}

func printable(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

// properties returns the lines of all schemas, as the comment at the top of properties.txt describes them.
func (s schemas) properties() ([]string, error) {
	byName := map[string]map[version]map[string]bool{}
	for file := range s {
		name, v, ok := versioned(schemaFile, file)
		if !ok {
			continue
		}
		top, _ := s.definitions(file)[name].(object)
		if top == nil {
			continue // it only has types that other schemas use
		}
		readOnly := map[string]bool{}
		if err := s.collect(typed{file, top, false}, "", 0, readOnly); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if byName[name] == nil {
			byName[name] = map[version]map[string]bool{}
		}
		byName[name][v] = readOnly
	}
	var lines []string
	for _, name := range sorted(byName) {
		lines = append(lines, block(name, byName[name])...)
	}
	return lines, nil
}

func (s schemas) definitions(file string) object {
	d, _ := s[file]["definitions"].(object)
	return d
}

// typed is a type, and the file that has it. References in it are relative to that file. readOnly says that the type, or a
// reference on the way to it, is marked as read-only.
type typed struct {
	file     string
	def      object
	readOnly bool
}

// collect adds the properties of a type to readOnly: by its JSON pointer, whether each is read-only. at is the pointer to the
// type. It does not look into a read-only property, because all in it is read-only, and not into arrays.
func (s schemas) collect(t typed, at string, depth int, readOnly map[string]bool) error {
	if depth > maxDepth {
		return errors.New("objects are nested too deep")
	}
	props, _ := t.def["properties"].(object)
	for name, p := range props {
		prop, _ := p.(object)
		pointer := at + "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(name)
		inner, err := s.typeOf(typed{file: t.file, def: prop})
		if err != nil {
			return fmt.Errorf("%s: %w", pointer, err)
		}
		if readOnly[pointer] = inner.readOnly; inner.readOnly {
			continue
		}
		if err := s.collect(inner, pointer, depth+1, readOnly); err != nil {
			return err
		}
	}
	return nil
}

// maxRefs is how many references may lead from a property to its type.
const maxRefs = 8

// typeOf follows the references of a property to its type. It stops at a type that is read-only, whatever that refers to.
func (s schemas) typeOf(t typed) (typed, error) {
	for range maxRefs {
		if t.def["readonly"] == true {
			t.readOnly = true
			return t, nil
		}
		ref, given := t.def["$ref"].(string)
		if !given {
			if t.def["$ref"] != nil {
				return t, errors.New("a reference is not a text")
			}
			var err error
			if ref, err = choose(t.def); err != nil || ref == "" {
				return t, err
			}
		}
		m := refForm.FindStringSubmatch(ref)
		if m == nil {
			return t, fmt.Errorf("the reference %q has an unknown form", ref)
		}
		swordfish, file, name := m[1] != "", m[2], m[3]
		if file == "" {
			file = t.file
		}
		if s[file] == nil && swordfish {
			return typed{}, nil // SNIA publishes these schemas, and the release has only a few of them
		}
		def, _ := s.definitions(file)[name].(object)
		if def == nil {
			return t, fmt.Errorf("the release does not have %s in %s", name, file)
		}
		t = typed{file: file, def: def}
	}
	return t, errors.New("a reference leads to too many others")
}

// choose returns the reference to follow where a type is one of several (anyOf), and "" where there are none:
//
//   - A link to another resource, if that is one of them. The other types are what a service may put in place of the link.
//   - The newest, if they are versions of one type.
//   - The only one that is not null.
func choose(def object) (string, error) {
	var refs []string
	alternatives, _ := def["anyOf"].([]any)
	for _, a := range alternatives {
		a, _ := a.(object)
		ref, ok := a["$ref"].(string)
		if strings.HasSuffix(ref, "/odata-v4.json#/definitions/idRef") {
			return ref, nil
		}
		if a["type"] == "null" {
			continue
		}
		if !ok {
			return "", errors.New("one of several types is not a reference")
		}
		refs = append(refs, ref)
	}
	if len(refs) < 2 {
		return strings.Join(refs, ""), nil
	}
	var newest, schema string
	var most version
	for _, ref := range refs {
		m := refForm.FindStringSubmatch(ref)
		if m == nil {
			return "", fmt.Errorf("the reference %q has an unknown form", ref)
		}
		name, v, ok := versioned(schemaFile, m[2])
		if !ok || schema != "" && schema != name+" "+m[3] {
			return "", errors.New("the types to choose from are not versions of one type")
		}
		schema = name + " " + m[3]
		if newest == "" || slices.Compare(v[:], most[:]) > 0 {
			newest, most = ref, v
		}
	}
	return newest, nil
}

// block returns the lines of one schema: its versions, then each property with the ranges of versions that have it.
func block(name string, by map[version]map[string]bool) []string {
	versions, all := make([]version, 0, len(by)), map[string]bool{}
	for v, readOnly := range by {
		versions = append(versions, v)
		for p := range readOnly {
			all[p] = true
		}
	}
	slices.SortFunc(versions, func(a, b version) int { return slices.Compare(a[:], b[:]) })
	head := name
	for i := 0; i < len(versions); {
		j := i
		for j+1 < len(versions) && versions[j+1] == (version{versions[j][0], versions[j][1], versions[j][2] + 1}) {
			j++
		}
		if head += " " + versions[i].String(); j > i {
			head += "-" + strconv.Itoa(versions[j][2])
		}
		i = j + 1
	}
	lines := []string{head}
	for _, p := range sorted(all) {
		for _, readOnly := range []bool{true, false} {
			line := p
			if !readOnly {
				line = "=" + p
			}
			has := func(i int) bool {
				marked, ok := by[versions[i]][p]
				return ok && marked == readOnly
			}
			if r := ranges(versions, has); r != "" {
				lines = append(lines, line+r)
			}
		}
	}
	return lines
}

// ranges returns the ranges of versions that has is true for, each with a blank before it.
func ranges(versions []version, has func(i int) bool) string {
	out := ""
	for i := 0; i < len(versions); i++ {
		if !has(i) {
			continue
		}
		from := i
		for i+1 < len(versions) && has(i+1) {
			i++
		}
		out += " " + versions[from].String() + "-"
		if i+1 < len(versions) {
			out += versions[i].String()
		}
	}
	return out
}

func sorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// messages returns the lines of the newest message registry of this name in dir, and its version.
func messages(dir, name string) (lines []string, newest version, err error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, newest, err
	}
	for _, f := range files {
		if of, v, ok := versioned(registry, f.Name()); ok && of == name && slices.Compare(v[:], newest[:]) > 0 {
			newest = v
		}
	}
	//nolint:gosec // the directory is what the user names, and the file name is made of numbers
	data, err := os.ReadFile(filepath.Join(dir, name+"."+newest.String()+".json"))
	if err != nil {
		return nil, newest, err
	}
	var doc struct {
		Messages map[string]struct{ Message, Resolution, Severity string }
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, newest, err
	}
	for _, id := range sorted(doc.Messages) {
		m := doc.Messages[id]
		if m.Message == "" || strings.ContainsAny(m.Message+m.Resolution+m.Severity, "\t\n") {
			return nil, newest, fmt.Errorf("message %s would break the file", id)
		}
		lines = append(lines, id+"\t"+m.Severity+"\t"+m.Message+"\t"+m.Resolution)
	}
	return lines, newest, nil
}

// text returns a data file: a comment on what it holds, the checksum of its lines, and the lines.
func text(comment string, lines []string) string {
	body := strings.Join(lines, "\n") + "\n"
	sum := sha256.Sum256([]byte(body))
	return "# " + strings.ReplaceAll(comment, "\n", "\n# ") +
		"\n# sha256 of the lines below: " + hex.EncodeToString(sum[:]) + "\n" + body
}

func generate(release, from, to string) error {
	all, err := read(filepath.Join(from, "json-schema"))
	if err != nil {
		return err
	}
	names, err := all.names()
	if err != nil {
		return err
	}
	properties, err := all.properties()
	if err != nil {
		return err
	}
	base, v, err := messages(filepath.Join(from, "registries"), "Base")
	if err != nil {
		return err
	}
	var events []string
	for _, name := range []string{"ResourceEvent", "SensorEvent"} {
		lines, v, err := messages(filepath.Join(from, "registries"), name)
		if err != nil {
			return err
		}
		for _, line := range lines {
			events = append(events, fmt.Sprintf("%s.%d.%d.%s", name, v[0], v[1], line))
		}
	}
	for file, content := range map[string]string{
		"names.txt": text("From the JSON schemas of DMTF's Redfish release "+release+". See LICENSE-DMTF.md.\n"+
			"Every name of a property, then with = every value of an enum that is not the name of a property.", names),
		"properties.txt": text("From the JSON schemas of DMTF's Redfish release "+release+". See LICENSE-DMTF.md.\n"+
			"A schema and its versions, where 1.2.0-3 is 1.2.0 to 1.2.3. Below it the JSON pointers of its properties, each\n"+
			"with the ranges of versions that mark it as read-only, and after = with those that have it and do not mark it.\n"+
			"What is in a read-only property or in an array is not listed. A range without an end goes to the newest version.",
			properties),
		"messages.txt": text("From the message registry Base "+v.String()+" of DMTF's Redfish release "+release+
			". See LICENSE-DMTF.md.\n"+
			"With tabs between them: the message, its severity, its text and its resolution.", base),
		"events.txt": text("From the newest message registries ResourceEvent and SensorEvent of DMTF's Redfish release "+release+
			". See LICENSE-DMTF.md.\n"+
			"With tabs between them: the MessageId, the message's severity, its text and its resolution.", events),
	} {
		//nolint:gosec // sources of the package, which everybody may read
		if err := os.WriteFile(filepath.Join(to, file), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: generate <release> <unpacked publications> <directory to write to>")
		os.Exit(2)
	}
	if err := generate(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		os.Exit(1)
	}
}
