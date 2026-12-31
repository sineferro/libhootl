// SPDX-License-Identifier: BSD-3-Clause

package records

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"go.yaml.in/yaml/v3"
)

// Files that people have are written with these keys, so a file of testdata/keys changes only if theirs are to be refused. Each
// sets every field of a record, and each number in it is another, so that no two keys can change places.
func TestKeysOfAFile(t *testing.T) {
	for name, r := range map[string]Record{"full": &Full{}, "compact": &Compact{}, "event-only": &EventOnly{},
		"fru-locator": &FRULocator{}, "controller-locator": &ControllerLocator{}} {
		text, err := os.ReadFile(filepath.Join("testdata", "keys", name+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		read := yaml.NewDecoder(bytes.NewReader(text))
		read.KnownFields(true)
		if err := read.Decode(r); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		wantAllSet(t, name, reflect.ValueOf(r).Elem())
		var again bytes.Buffer
		write := yaml.NewEncoder(&again)
		write.SetIndent(2)
		if err := write.Encode(r); err != nil || again.String() != string(text) {
			t.Errorf("%s is written as\n%s%v, want\n%s", name, again.String(), err, text)
		}
	}
}

// wantAllSet fails for a field that is zero, whose key the file does not have.
func wantAllSet(t *testing.T, name string, v reflect.Value) {
	t.Helper()
	for i := range v.NumField() {
		field, value := name+" "+v.Type().Field(i).Name, v.Field(i)
		if value.IsZero() {
			t.Errorf("%s: not set", field)
		} else if value.Kind() == reflect.Struct {
			wantAllSet(t, field, value)
		}
	}
}
