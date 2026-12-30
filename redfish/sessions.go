// SPDX-License-Identifier: BSD-3-Clause

package redfish

import "strings"

// StandardSessions is the path of the session collection that every service has.
const StandardSessions = "/redfish/v1/SessionService/Sessions"

// maxSessions is how long the path of a session collection may be.
const maxSessions = 1024

// NamedSessions returns the path of the session collection that the Links of a service root name, without a slash at the end. A
// service may have it at another path than StandardSessions. get must return the body of a path that the service answered with a
// 2xx status, and false for any other. NamedSessions asks for the path without and with a slash at the end.
//
// It returns false if the root names none, if the path has a query, a fragment or a . or .. segment or is not below /redfish/v1/,
// or if there is no session collection at the path.
func NamedSessions(root []byte, get func(path string) ([]byte, bool)) (string, bool) {
	named, ok := text(root, "/Links/Sessions/@odata.id")
	if !ok || len(named) > maxSessions {
		return "", false
	}
	ref := ParseRef(named)
	if ref.External || ref.Fragment || !followed(ref.Key) || !strings.HasPrefix(ref.Key, "/redfish/v1/") {
		return "", false
	}
	body, ok := get(ref.Key)
	if !ok {
		body, ok = get(ref.Key + "/")
	}
	if !ok {
		return "", false
	}
	typ, ok := text(body, "/@odata.type")
	if !ok || !strings.HasPrefix(typ, "#SessionCollection.") {
		return "", false
	}
	return ref.Key, true
}
