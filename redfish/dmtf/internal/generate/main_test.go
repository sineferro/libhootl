// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// release is a small release: three versions of one schema, and what they refer to.
var release = map[string]string{
	"json-schema/Thing.v1_0_0.json": `{"definitions": {"Thing": {"properties": {
		"Id": {"$ref": "http://redfish.dmtf.org/schemas/v1/Common.json#/definitions/Id", "readonly": true},
		"Name": {"type": "string"},
		"Status": {"$ref": "http://redfish.dmtf.org/schemas/v1/Common.json#/definitions/Status"}}}}}`,
	"json-schema/Thing.v1_0_1.json": `{"definitions": {"Thing": {"properties": {
		"Id": {"$ref": "http://redfish.dmtf.org/schemas/v1/Common.json#/definitions/Id", "readonly": true},
		"Name": {"type": "string", "readonly": true},
		"Status": {"anyOf": [{"$ref": "http://redfish.dmtf.org/schemas/v1/Common.json#/definitions/Status"},
			{"type": "null"}]}}}}}`,
	"json-schema/Thing.v1_10_0.json": `{"definitions": {
		"Thing": {"properties": {
			"Id": {"$ref": "http://redfish.dmtf.org/schemas/v1/Common.json#/definitions/Id", "readonly": true},
			"Name": {"type": "string", "readonly": false},
			"Local/~Part": {"$ref": "#/definitions/Part"},
			"Peer": {"$ref": "http://redfish.dmtf.org/schemas/v1/Common.json#/definitions/Link"},
			"List": {"type": "array", "items": {"$ref": "#/definitions/Part"}}}},
		"Part": {"properties": {"Size": {"type": "integer", "readonly": true},
			"Color": {"enum": ["Red", "Name", "Light blue"]}}}}}`,
	"json-schema/Common.json": `{"definitions": {
		"Id": {"type": "string"},
		"Link": {"readonly": true, "properties": {"@odata.id": {"type": "string"}}},
		"Status": {"properties": {"Health": {"type": "string", "readonly": true}, "Note": {"type": "string"}}}}}`,
	"json-schema/Place.json": `{"definitions": {"Place": {"anyOf": [
		{"$ref": "http://redfish.dmtf.org/schemas/v1/Place.v1_9_0.json#/definitions/Place"},
		{"$ref": "http://redfish.dmtf.org/schemas/v1/Place.v1_10_0.json#/definitions/Place"},
		{"$ref": "http://redfish.dmtf.org/schemas/v1/Place.v1_2_0.json#/definitions/Place"}]}}}`,
	"json-schema/Place.v1_2_0.json":  `{"definitions": {"Place": {"properties": {"Old": {"readonly": true}}}}}`,
	"json-schema/Place.v1_9_0.json":  `{"definitions": {"Place": {"properties": {"Old": {"readonly": true}}}}}`,
	"json-schema/Place.v1_10_0.json": `{"definitions": {"Place": {"properties": {"Slot": {"readonly": true}, "Note": {}}}}}`,
	"json-schema/odata-v4.json": `{"definitions": {"id": {"type": "string", "readonly": true},
		"idRef": {"properties": {"@odata.id": {"$ref": "#/definitions/id"}}}}}`,
	"json-schema/Peer.json": `{"definitions": {"Peer": {"anyOf": [
		{"$ref": "http://redfish.dmtf.org/schemas/v1/odata-v4.json#/definitions/idRef"},
		{"$ref": "http://redfish.dmtf.org/schemas/v1/Peer.v1_0_0.json#/definitions/Peer"}]}}}`,
	"json-schema/Peer.v1_0_0.json": `{"definitions": {"Peer": {"properties": {
		"@odata.id": {"$ref": "http://redfish.dmtf.org/schemas/v1/odata-v4.json#/definitions/id"},
		"Self": {"$ref": "http://redfish.dmtf.org/schemas/v1/Peer.json#/definitions/Peer"},
		"Place": {"$ref": "http://redfish.dmtf.org/schemas/v1/Place.json#/definitions/Place"},
		"Links": {"properties": {"Next": {"$ref": "http://redfish.dmtf.org/schemas/v1/Peer.json#/definitions/Peer"}}},
		"Pool": {"$ref": "http://redfish.dmtf.org/schemas/swordfish/v1/Pool.json#/definitions/Pool"},
		"Volume": {"$ref": "http://redfish.dmtf.org/schemas/swordfish/v1/Volume.json#/definitions/Volume"}}}}}`,
	"json-schema/Volume.json":           `{"definitions": {"Volume": {"properties": {"Size": {"readonly": true}}}}}`,
	"json-schema/OnlyTypes.v1_0_0.json": `{"definitions": {"Other": {"properties": {"Hidden": {"readonly": true}}}}}`,
	"registries/Base.1.9.0.json":        `{"Messages": {"Old": {"Message": "Old.", "Resolution": "None.", "Severity": "OK"}}}`,
	"registries/Base.1.10.0.json":       `{"Messages": {"New": {"Message": "New %1.", "Resolution": "None.", "Severity": "OK"}}}`,
	"registries/SensorEvent.1.9.7.json": `{"Messages": {"Old": {"Message": "Old.", "Resolution": "None.", "Severity": "OK"}}}`,
	"registries/SensorEvent.1.10.2.json": `{"Messages": {"Hot": {"Message": "Hot %1.", "Resolution": "None.",
		"Severity": "Critical"}}}`,
	"registries/ResourceEvent.2.0.0.json": `{"Messages": {"Gone": {"Message": "Gone.", "Resolution": "None.",
		"Severity": "Warning"}}}`,
	"registries/Task.2.0.0.json": `{"Messages": {"Task": {"Message": "Task.", "Resolution": "None.", "Severity": "OK"}}}`,
}

func unpacked(t *testing.T, files ...map[string]string) string {
	dir := t.TempDir()
	for _, m := range files {
		for name, body := range m {
			at := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(at, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func TestGenerate(t *testing.T) {
	out := t.TempDir()
	if err := generate("9.9", unpacked(t, release), out); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"names.txt": "@odata.id\nColor\nHealth\nHidden\nId\nLinks\nList\nLocal/~Part\nName\nNext\nNote\nOld\nPeer\nPlace\n" +
			"Pool\nSelf\nSize\nSlot\nStatus\nVolume\n=Red\n",
		"properties.txt": "Peer 1.0.0\n/@odata.id 1.0.0-\n=/Links 1.0.0-\n=/Links/Next 1.0.0-\n/Links/Next/@odata.id 1.0.0-\n" +
			"=/Place 1.0.0-\n=/Place/Note 1.0.0-\n/Place/Slot 1.0.0-\n=/Pool 1.0.0-\n=/Self 1.0.0-\n/Self/@odata.id 1.0.0-\n" +
			"=/Volume 1.0.0-\n/Volume/Size 1.0.0-\n" +
			"Place 1.2.0 1.9.0 1.10.0\n=/Note 1.10.0-\n/Old 1.2.0-1.9.0\n/Slot 1.10.0-\n" +
			"Thing 1.0.0-1 1.10.0\n/Id 1.0.0-\n=/List 1.10.0-\n=/Local~1~0Part 1.10.0-\n=/Local~1~0Part/Color 1.10.0-\n" +
			"/Local~1~0Part/Size 1.10.0-\n/Name 1.0.1-1.0.1\n=/Name 1.0.0-1.0.0 1.10.0-\n/Peer 1.10.0-\n" +
			"=/Status 1.0.0-1.0.1\n/Status/Health 1.0.0-1.0.1\n=/Status/Note 1.0.0-1.0.1\n",
		"messages.txt": "New\tOK\tNew %1.\tNone.\n",
		"events.txt":   "ResourceEvent.2.0.Gone\tWarning\tGone.\tNone.\nSensorEvent.1.10.Hot\tCritical\tHot %1.\tNone.\n",
	} {
		data, err := os.ReadFile(filepath.Join(out, file))
		if err != nil {
			t.Fatal(err)
		}
		_, rest, _ := strings.Cut(string(data), "\n# sha256 of the lines below: ")
		if _, got, _ := strings.Cut(rest, "\n"); !strings.Contains(string(data), "release 9.9.") || got != want {
			t.Errorf("%s:\n%s\nwant after its comment:\n%s", file, data, want)
		}
	}
}

func TestGenerateRefuses(t *testing.T) {
	for name, file := range map[string]map[string]string{
		"a schema that is not JSON": {"json-schema/Bad.json": `{`},
		"a schema that is not there": {"json-schema/Bad.v1_0_0.json": thing(
			`{"$ref": "http://redfish.dmtf.org/schemas/v1/Gone.json#/definitions/X"}`)},
		"a type that its schema does not have": {"json-schema/Bad.v1_0_0.json": thing(`{"$ref": "#/definitions/Gone"}`)},
		"a reference in another form":          {"json-schema/Bad.v1_0_0.json": thing(`{"$ref": "Common.json#/$defs/Id"}`)},
		"a reference that is no text":          {"json-schema/Bad.v1_0_0.json": thing(`{"$ref": 7}`)},
		"types without an order": {"json-schema/Bad.v1_0_0.json": thing(
			`{"anyOf": [{"$ref": "http://redfish.dmtf.org/schemas/v1/Common.json#/definitions/Status"},
				{"$ref": "#/definitions/Bad"}]}`)},
		"versions of two types": {"json-schema/Bad.v1_0_0.json": thing(
			`{"anyOf": [{"$ref": "http://redfish.dmtf.org/schemas/v1/Place.v1_2_0.json#/definitions/Place"},
				{"$ref": "http://redfish.dmtf.org/schemas/v1/Peer.v1_0_0.json#/definitions/Peer"}]}`)},
		"a type or a plain value": {"json-schema/Bad.v1_0_0.json": thing(
			`{"anyOf": [{"$ref": "http://redfish.dmtf.org/schemas/v1/Common.json#/definitions/Status"}, {"type": "string"}]}`)},
		"a type that is itself": {"json-schema/Bad.v1_0_0.json": `{"definitions": {
			"Bad": {"properties": {"P": {"$ref": "#/definitions/Loop"}}}, "Loop": {"$ref": "#/definitions/Loop"}}}`},
		"an object in itself without end":  {"json-schema/Bad.v1_0_0.json": thing(`{"$ref": "#/definitions/Bad"}`)},
		"a property with a blank":          {"json-schema/Bad.json": `{"properties": {"A b": {}}}`},
		"a message with a tab in its text": {"registries/Base.1.11.0.json": `{"Messages": {"A": {"Message": "a\tb"}}}`},
	} {
		if err := generate("9.9", unpacked(t, release, file), t.TempDir()); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	if err := generate("9.9", t.TempDir(), t.TempDir()); err == nil {
		t.Error("an empty directory is accepted")
	}
}

// thing is a schema Bad whose one property is prop.
func thing(prop string) string {
	return `{"definitions": {"Bad": {"properties": {"P": ` + prop + `}}}}`
}

// Errata that follow one another are one range, also at the end of the list.
func TestBlock(t *testing.T) {
	marked := map[string]bool{"/Id": true}
	got := block("Thing", map[version]map[string]bool{{1, 0, 0}: {}, {1, 0, 2}: marked, {1, 0, 3}: marked})
	if want := []string{"Thing 1.0.0 1.0.2-3", "/Id 1.0.2-"}; !slices.Equal(got, want) {
		t.Errorf("block = %q, want %q", got, want)
	}
}
