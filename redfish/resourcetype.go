// SPDX-License-Identifier: BSD-3-Clause

package redfish

import "strings"

// ResourceType returns the type in the value of an @odata.type, with or without its #. It is ComputerSystem for
// #ComputerSystem.v1_20_0.ComputerSystem, and ChassisCollection for #ChassisCollection.ChassisCollection.
func ResourceType(odataType string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(odataType, "#"), ".")
	return name
}

// ResourceTypeOf returns the type of the resource in a body, as ResourceType does. It is "" if the body has no @odata.type, has
// two, or cannot be read.
func ResourceTypeOf(body []byte) string {
	t, ok := text(body, "/@odata.type")
	if !ok {
		return ""
	}
	return ResourceType(t)
}
