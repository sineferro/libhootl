// SPDX-License-Identifier: BSD-3-Clause

// Package sealedtest makes a test fail when the form of a saved state has changed but its version has not. Without such a test
// the mistake is easy to miss: a decoder may load an old state without an error and leave a new field at zero.
//
// The test compares the Go type of the state, with its tags, with a description in a file. It does not see everything. Change the
// version yourself for
//
//   - a new meaning of a value, such as milliseconds in place of seconds
//   - a change in how a type encodes itself, or in the types that an interface holds. A field of such a type fails the test until
//     you give a reason why it is right
//   - other options of the encoder, a marshaler that is passed to it, or a change between encoding/json and its v2
//
// The test does not show that files of older releases can still be read. Keep one of them, and read it in a test.
//
// The flag -update comes from package testing/update. A test package that uses this one must not define a flag -update of its
// own, because a flag that is defined twice panics. It calls update.Asked instead.
package sealedtest

import (
	"cmp"
	"encoding"
	"encoding/gob"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock/duration"
	"github.com/sineferro/libhootl/testing/update"
)

// Gob fails the test if T has another form for encoding/gob than the one in file, such as testdata/state.txt, and version is the
// same. After you have changed the version, run the test with -update: it writes the new form into the file. It never writes the
// form of a version that the file already has.
//
// version is the Version of a sealed.Format, or the number that the program writes itself: this package has no need of a sealed
// file.
//
// Gob also fails for each field that is not saved, or whose form cannot be seen. unseen has the reasons why that is right, by the
// name of the field as the failure prints it. A name in unseen that is not such a field fails too.
func Gob[T any](t testing.TB, file string, version int, unseen map[string]string) {
	t.Helper()
	is(t, walkerOf("gob", reflect.TypeFor[T]()), file, version, unseen)
}

// JSON is Gob for encoding/json, of either version. A field with the tag "-" needs no reason.
func JSON[T any](t testing.TB, file string, version int, unseen map[string]string) {
	t.Helper()
	is(t, walkerOf("JSON", reflect.TypeFor[T]()), file, version, unseen)
}

func is(t testing.TB, w *walker, file string, version int, unseen map[string]string) {
	t.Helper()
	for _, field := range slices.Sorted(maps.Keys(w.unseen)) {
		if unseen[field] == "" {
			t.Errorf("%s: %s. Change that, or give the test the reason why it is right", field, w.unseen[field])
		}
	}
	for _, field := range slices.Sorted(maps.Keys(unseen)) {
		if w.unseen[field] == "" {
			t.Errorf("%s is no field that is not saved or cannot be told: take it out of the test's list", field)
		}
	}
	form := "encoded by " + w.encoding + "\n" + strings.Join(slices.Sorted(maps.Keys(w.lines)), "")
	b, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%v", err)
		return
	}
	of := fmt.Sprintf("version %d", version)
	was, before, _ := strings.Cut(string(b), "\n")
	again := fmt.Sprintf("go test -run '^%s$' . -update", strings.ReplaceAll(t.Name(), "/", "$/^"))
	switch {
	case was == of && before == form:
	case was == of:
		t.Errorf("what is saved has changed, and its version has not:\n%sChange the version, and then run in this package: %s",
			difference(before, form), again)
	case update.Asked():
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), //nolint:gosec // it is for all to read, as is the file
			os.WriteFile(file, []byte(of+"\n"+form), 0o644)); err != nil { //nolint:gosec // as above
			t.Errorf("%v", err)
		}
	case err != nil:
		t.Errorf("there is no %s. Run in this package: %s", file, again)
	default:
		t.Errorf("%s is of %s, and the code has %s. Run in this package: %s", file, was, of, again)
	}
}

func difference(before, after string) string {
	was, is := strings.SplitAfter(before, "\n"), strings.SplitAfter(after, "\n")
	var b strings.Builder
	for _, line := range was {
		if !slices.Contains(is, line) {
			b.WriteString("  - " + line)
		}
	}
	for _, line := range is {
		if !slices.Contains(was, line) {
			b.WriteString("  + " + line)
		}
	}
	return b.String()
}

// walker collects a line for each place in the state. The names of types are not in a saved file, so the lines have them only for
// types that encode themselves.
type walker struct {
	encoding string
	own      []reflect.Type          // the interfaces of a type that encodes itself
	within   map[reflect.Type]string // the structs that the walk is in, by their paths
	lines    map[string]bool
	unseen   map[string]string // by the name of a field, what is wrong with it
}

func walkerOf(encoding string, t reflect.Type) *walker {
	w := &walker{encoding: encoding, own: encoders[encoding], within: map[reflect.Type]string{}, lines: map[string]bool{},
		unseen: map[string]string{}}
	w.line(".", w.name(t, "", t.String()), "")
	return w
}

// encoders are the interfaces of types that encode or decode themselves. A type that only decodes itself is included, because it
// reads another form than its fields show.
var encoders = map[string][]reflect.Type{
	"gob": {reflect.TypeFor[gob.GobEncoder](), reflect.TypeFor[gob.GobDecoder](),
		reflect.TypeFor[encoding.BinaryMarshaler](), reflect.TypeFor[encoding.BinaryUnmarshaler]()},
	"JSON": {reflect.TypeFor[json.Marshaler](), reflect.TypeFor[json.Unmarshaler](),
		reflect.TypeFor[json.MarshalerTo](), reflect.TypeFor[json.UnmarshalerFrom](),
		reflect.TypeFor[encoding.TextMarshaler](), reflect.TypeFor[encoding.TextAppender](),
		reflect.TypeFor[encoding.TextUnmarshaler]()},
}

func (w *walker) line(path, is, options string) { w.lines[path+" "+is+options+"\n"] = true }

func (w *walker) encodesItself(t reflect.Type) bool {
	p := reflect.PointerTo(t)
	return t.Kind() != reflect.Interface && slices.ContainsFunc(w.own, p.Implements)
}

// name returns the words for a type and adds lines for all that is in it. path is the place in the state. field is the name of
// the field in unseen.
func (w *walker) name(t reflect.Type, path, field string) string {
	if t == reflect.TypeFor[time.Time]() || t == reflect.TypeFor[duration.Duration]() { // whose forms Go and libhootl keep
		return t.String()
	}
	if t.Kind() != reflect.Pointer && w.encodesItself(t) {
		w.unseen[field] = t.String() + " encodes itself, and how is not to be seen"
		return t.String() + ", which encodes itself"
	}
	switch t.Kind() {
	case reflect.Pointer:
		return "*" + w.name(t.Elem(), path, field)
	case reflect.Slice:
		return "[]" + w.element(t.Elem(), path+"[]", field)
	case reflect.Array:
		return fmt.Sprintf("[%d]%s", t.Len(), w.element(t.Elem(), path+"[]", field))
	case reflect.Map:
		return fmt.Sprintf("map[%s]%s", w.name(t.Key(), path+"{key}", field), w.name(t.Elem(), path+"{}", field))
	case reflect.Struct:
		if at, is := w.within[t]; is {
			return "struct as " + at
		}
		w.within[t] = cmp.Or(path, ".")
		defer delete(w.within, t)
		if t.Name() != "" {
			field = t.String()
		}
		if w.encoding == "gob" {
			w.gobFields(t, path, field)
		} else {
			w.members(t, path, field, map[string]bool{})
		}
		return "struct"
	case reflect.Interface:
		w.unseen[field] = "an interface may have anything in it"
	case reflect.Chan, reflect.Func:
		w.unseen[field] = "a " + t.Kind().String() + " cannot be saved"
	}
	return t.Kind().String()
}

// element returns the words for the items of a list. JSON writes a list of bytes as one text, but a list of a named byte type may
// be a list.
func (w *walker) element(t reflect.Type, path, field string) string {
	is := w.name(t, path, field)
	if w.encoding == "JSON" && t.Kind() == reflect.Uint8 && t.Name() != "uint8" {
		return "a type of " + is
	}
	return is
}

func (w *walker) gobFields(t reflect.Type, path, of string) {
	for f := range t.Fields() {
		holds := f.Type
		for holds.Kind() == reflect.Pointer {
			holds = holds.Elem()
		}
		field := of + "." + f.Name
		if !f.IsExported() || holds.Kind() == reflect.Chan || holds.Kind() == reflect.Func {
			w.unseen[field] = "it is not saved, as gob leaves out such a field"
			continue
		}
		at := path + "." + f.Name
		w.line(at, w.name(f.Type, at, field), "")
	}
}

// members adds the lines of a struct, and then those of the structs that are embedded in it, whose members JSON puts beside its
// own.
func (w *walker) members(t reflect.Type, path, of string, taken map[string]bool) {
	var embedded []reflect.StructField
	for f := range t.Fields() {
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, options, _ := strings.Cut(tag, ",")
		field := of + "." + f.Name
		holds := f.Type
		if holds.Kind() == reflect.Pointer {
			holds = holds.Elem()
		}
		if embeds := f.Anonymous && name == "" || slices.Contains(strings.Split(options, ","), "embed"); embeds {
			if holds.Kind() == reflect.Struct && !w.encodesItself(holds) {
				embedded = append(embedded, f)
				continue
			}
			if holds.Kind() == reflect.Map || w.encodesItself(holds) {
				w.unseen[field] = "it may have any member in it"
				continue
			}
		}
		if !f.IsExported() {
			w.unseen[field] = "it is not saved, as JSON leaves out such a field"
			continue
		}
		if name == "" {
			name = f.Name
		}
		if taken[name] {
			w.unseen[field] = "the name " + name + " is another field's too"
			continue
		}
		taken[name] = true
		if options != "" {
			options = "," + options
		}
		at := path + "." + name
		w.line(at, w.name(f.Type, at, field), options)
	}
	for _, f := range embedded {
		holds := f.Type
		if holds.Kind() == reflect.Pointer {
			holds = holds.Elem()
		}
		if _, is := w.within[holds]; is {
			w.unseen[of+"."+f.Name] = "it is embedded in itself"
			continue
		}
		field := of + "." + f.Name
		if holds.Name() != "" {
			field = holds.String()
		}
		w.within[holds] = cmp.Or(path, ".")
		w.members(holds, path, field, taken)
		delete(w.within, holds)
	}
}
