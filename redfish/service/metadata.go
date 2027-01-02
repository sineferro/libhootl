// SPDX-License-Identifier: BSD-3-Clause

package service

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/sineferro/libhootl/redfish"
)

// maxWalk is how many resources $metadata looks at for their types.
const maxWalk = 2048

// metadata answers $metadata: the schemas of the resources that links lead to from the root.
func (q *request) metadata() {
	namespaces := map[string]string{} // namespace to the name of its schema
	seen := map[string]bool{rootPath: true}
	for queue := []string{rootPath}; len(queue) > 0; queue = queue[1:] {
		res, ok := q.resource(queue[0])
		if !ok {
			continue
		}
		var typed struct {
			Type string `json:"@odata.type"`
		}
		if json.Unmarshal(res.json, &typed) == nil && typed.Type != "" {
			name, rest, _ := strings.Cut(strings.TrimPrefix(typed.Type, "#"), ".")
			namespaces[name] = name
			if version, _, versioned := strings.Cut(rest, "."); versioned {
				namespaces[name+"."+version] = name
			}
		}
		links, _ := redfish.Links(res.json)
		for _, l := range links {
			ref := redfish.ParseRef(l.Raw)
			if l.Kind == redfish.ToResource && !ref.External && !ref.Fragment && !seen[ref.Key] && len(seen) < maxWalk {
				seen[ref.Key] = true
				queue = append(queue, ref.Key)
			}
		}
	}
	var b bytes.Buffer
	escaped := func(s string) {
		_ = xml.EscapeText(&b, []byte(s)) // a buffer takes all
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<edmx:Edmx xmlns:edmx="http://docs.oasis-open.org/odata/ns/edmx" Version="4.0">` + "\n")
	for _, ns := range slices.Sorted(maps.Keys(namespaces)) {
		b.WriteString(`<edmx:Reference Uri="http://redfish.dmtf.org/schemas/v1/`)
		escaped(namespaces[ns])
		b.WriteString(`_v1.xml"><edmx:Include Namespace="`)
		escaped(ns)
		b.WriteString(`"/></edmx:Reference>` + "\n")
	}
	b.WriteString(`<edmx:DataServices><Schema xmlns="http://docs.oasis-open.org/odata/ns/edm" Namespace="Service">` +
		`<EntityContainer Name="Service" Extends="ServiceRoot.v1_17_0.ServiceContainer"/></Schema></edmx:DataServices>` +
		"\n</edmx:Edmx>\n")
	q.w.Header().Set("Allow", readable)
	q.send(http.StatusOK, "application/xml", b.Bytes())
}
