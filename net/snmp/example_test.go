// SPDX-License-Identifier: BSD-3-Clause

package snmp_test

import (
	"fmt"

	"github.com/sineferro/libhootl/net/snmp"
)

// name is a View of one instance that cannot be set.
type name struct{}

var sysName = snmp.OID{1, 3, 6, 1, 2, 1, 1, 5, 0}

func (name) Get(o snmp.OID) snmp.Value {
	if o.Compare(sysName) != 0 {
		return snmp.NoSuchObject
	}
	return snmp.Text("strip")
}

func (n name) Next(after snmp.OID) (snmp.Binding, bool) {
	return snmp.Binding{OID: sysName, Value: n.Get(sysName)}, after.Compare(sysName) < 0
}

func (name) Check([]snmp.Binding) (func() error, error) {
	return nil, &snmp.SetError{Status: snmp.StatusNotWritable}
}

// A program serves what it has to show. Here one request is answered without a socket: a GetNext of 1.3 with the community
// "public".
func Example() {
	a, err := snmp.New(snmp.Config{
		View:        func() snmp.View { return name{} },
		Communities: []snmp.Community{{Name: "public"}},
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	request := []byte("\x30\x1f\x02\x01\x01\x04\x06public\xa1\x12\x02\x01\x01\x02\x01\x00\x02\x01\x00" +
		"\x30\x07\x30\x05\x06\x01\x2b\x05\x00")
	answer := a.Answer(request)
	fmt.Printf("%d bytes that end in %q\n", len(answer), answer[len(answer)-5:])
	// To answer on a port until the context ends: a.Serve(ctx, conn).
	// Output: 45 bytes that end in "strip"
}
