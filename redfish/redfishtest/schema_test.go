// SPDX-License-Identifier: BSD-3-Clause

package redfishtest_test

import (
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/redfish/redfishtest"
)

func TestUnknown(t *testing.T) {
	const outlet = `{"@odata.type":"#Outlet.v1_4_0.Outlet","@odata.id":"/o","Id":"1","Name":"n",`
	for _, c := range []struct {
		name, body string
		want       []string
	}{
		{"all known", outlet + `"PowerState":"On","PowerState@Redfish.AllowableValues":["On"],"PowerWatts":{"Reading":1},` +
			`"Actions":{"#Outlet.PowerControl":{"target":"/t"}},"Links":{"BranchCircuit":{"@odata.id":"/c"}},` +
			`"Oem":{"Maker":{"Any":1}}}`, nil},
		{"a property", outlet + `"Watts":1}`, []string{"/Watts"}},
		{"one of another schema", outlet + `"SerialNumber":"x"}`, []string{"/SerialNumber"}},
		{"inside an object", outlet + `"Status":{"Well":1}}`, []string{"/Status/Well"}},
		{"inside a read-only one", outlet + `"PowerWatts":{"Nonsense":1}}`, []string{"/PowerWatts/Nonsense"}},
		{"inside an array", outlet + `"ElectricalConsumerNames":[{"Nonsense":1}]}`,
			[]string{"/ElectricalConsumerNames/0/Nonsense"}},
		{"the base of an annotation", outlet + `"Watts@Redfish.AllowableValues":[]}`, []string{"/Watts@Redfish.AllowableValues"}},
		{"an embedded resource", outlet + `"Links":{"BranchCircuit":{"@odata.type":"#Circuit.v1_8_0.Circuit","Wrong":1}}}`,
			[]string{"/Links/BranchCircuit/Wrong"}},
		{"no type", `{"@odata.id":"/o"}`, []string{"/@odata.type"}},
		{"a version there is not", `{"@odata.type":"#Outlet.v9_0_0.Outlet"}`, []string{"/@odata.type"}},
		{"a collection", `{"@odata.type":"#OutletCollection.OutletCollection","@odata.id":"/o","Name":"n","Members":[],` +
			`"Members@odata.count":0}`, nil},
		{"a collection of nothing", `{"@odata.type":"#NoneCollection.NoneCollection"}`, []string{"/@odata.type"}},
		{"a property of a collection", `{"@odata.type":"#OutletCollection.OutletCollection","Id":"1"}`, []string{"/Id"}},
		{"not an object", `[]`, []string{""}},
	} {
		if got := redfishtest.Unknown([]byte(c.body)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// DMTF's own example has only what its schemas have, but for what is older or newer than the data.
func TestUnknownOfTheExample(t *testing.T) {
	checked := 0
	tree := os.DirFS(redfishtest.Path(redfishtest.Rackmount))
	if err := fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(name, ".json") || !strings.HasPrefix(name, "Chassis") {
			return err
		}
		body, err := fs.ReadFile(tree, name)
		if u := redfishtest.Unknown(body); u != nil {
			t.Errorf("%s: %q", name, u)
		}
		checked++
		return err
	}); err != nil || checked == 0 {
		t.Fatal(checked, err)
	}
}
