// SPDX-License-Identifier: BSD-3-Clause

package redfish

import (
	"github.com/sineferro/libhootl/encoding/jsondoc"
)

// Address names one value in a body, in one of two ways:
//
//   - Pointer is the JSON pointer to it.
//   - Property names a metric of a MetricReport by its MetricProperty, and the value is its MetricValue. Give ID as well if
//     several metrics have the same property: it is the MetricId. Metrics may move in the list from one report to the next, so a
//     pointer would find another one.
type Address struct {
	Pointer, Property, ID string
}

const metricValues = "/MetricValues"

// LocateAddresses returns where the values of all these addresses are. It reads the body only once. found[i] says whether as[i]
// names exactly one value, and spans[i] where it is. The error is only for a body that is not one object, or that has a
// jsondoc.Fault. If all addresses are pointers, use jsondoc.LocateAll.
func LocateAddresses(body []byte, as []Address) (spans []jsondoc.Span, found []bool, err error) {
	pointers := make([]string, len(as))
	var metrics []int
	for i, a := range as {
		switch {
		case a.Property != "" && a.Pointer == "":
			pointers[i], metrics = metricValues, append(metrics, i)
		case a.Property == "" && a.ID == "":
			pointers[i] = a.Pointer
		}
	}
	spans, found, err = jsondoc.LocateAll(body, pointers)
	if err != nil || len(metrics) == 0 || !found[metrics[0]] {
		return spans, found, err
	}
	list := spans[metrics[0]]
	for _, i := range metrics {
		spans[i], found[i] = jsondoc.Span{}, false
	}
	entries, err := jsondoc.Elements(body[list.Start:list.End])
	if err != nil {
		return spans, found, nil // it is not an array
	}
	matches := make([]int, len(as))
	for _, e := range entries {
		at := list.Start + e.Start
		entry := body[at : list.Start+e.End]
		members, err := jsondoc.Members(entry)
		if err != nil {
			continue
		}
		property, ok := stringOf(entry, members, "MetricProperty")
		if !ok {
			continue
		}
		id, _ := stringOf(entry, members, "MetricId")
		value := jsondoc.Index(members, "MetricValue")
		for _, i := range metrics {
			if property != as[i].Property || as[i].ID != "" && id != as[i].ID {
				continue
			}
			matches[i]++
			if found[i] = value >= 0 && matches[i] == 1; found[i] {
				v := members[value].Value
				spans[i] = jsondoc.Span{Start: at + v.Start, End: at + v.End}
			}
		}
	}
	return spans, found, nil
}

// stringOf returns the string that the member with this name holds.
func stringOf(object []byte, members []jsondoc.Member, name string) (string, bool) {
	i := jsondoc.Index(members, name)
	if i < 0 || object[members[i].Value.Start] != '"' {
		return "", false
	}
	var s string
	return s, jsondoc.Decode(object[members[i].Value.Start:members[i].Value.End], &s) == nil
}
