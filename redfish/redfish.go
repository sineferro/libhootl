// SPDX-License-Identifier: BSD-3-Clause

// Package redfish has what a client, a server or a test of Redfish needs besides HTTP. It works on the bodies and URLs of a
// service, and knows only the rules of Redfish, not a schema or a machine:
//
//   - ReadResource finds the links in a resource, and what kind each is. ParseRef makes one key from the ways to write a link.
//   - ResourceTypeOf says which type a resource has.
//   - ParseQuery reads the query of a request, and Inline does the $expand in it.
//   - ReadPatch reads which properties a PATCH or POST sets.
//   - LocateAddresses finds properties and the metrics of a MetricReport in the exact bytes of a body.
//   - NamedSessions finds where a service keeps its sessions.
//   - NeedsNoLogin, LastSegments and TagNamed have the rules for who may read, what ResourceNotFound names and If-Match.
//
// A service for a simulator is in package redfish/service.
//
// What is not special to Redfish is in package encoding/jsondoc: pointers, members, strict reading and comparing. What DMTF's
// schemas and messages say is in package redfish/dmtf, which this package does not import.
//
// A service may answer with anything. Everything here has limits, and no error quotes a body or a query.
package redfish
