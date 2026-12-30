// SPDX-License-Identifier: BSD-3-Clause

package redfish_test

import (
	"bytes"
	"fmt"

	"github.com/sineferro/libhootl/redfish"
)

func ExampleInline() {
	bodies := map[string]string{
		"/redfish/v1/Chassis/1": `{"Id": "1", "Links": {"ManagedBy": [{"@odata.id": "/redfish/v1/Managers/1"}]}}`}
	q, err := redfish.ParseQuery("$expand=.($levels=1)")
	if err != nil {
		panic(err)
	}
	get := func(path string, _ int) ([]byte, int, bool) {
		body, ok := bodies[path]
		return []byte(body), 5, ok
	}
	parts, err := redfish.Inline([]byte(`{"Members": [{"@odata.id": "/redfish/v1/Chassis/1"}]}`), *q.Expand, get,
		redfish.ExpandLimits{Bodies: 100, Bytes: 1 << 20})
	fmt.Printf("%s %v\n", bytes.Join(parts, nil), err)
	// Output: {"Members": [{"Id": "1", "Links": {"ManagedBy": [{"@odata.id": "/redfish/v1/Managers/1"}]}}]} <nil>
}
