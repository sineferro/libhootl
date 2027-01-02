// SPDX-License-Identifier: BSD-3-Clause

package service_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/sineferro/libhootl/redfish/service"
)

// lamp is a tree of one resource, as it was when the request came.
type lamp struct{ on bool }

func (l lamp) Resource(path string) (any, bool, bool) {
	const at = "/redfish/v1/Chassis/1"
	return map[string]any{"@odata.id": at, "@odata.type": "#Chassis.v1_27_0.Chassis", "Id": "1", "Name": "Lamp",
		"ChassisType": "Module", "LocationIndicatorActive": l.on}, false, path == at
}

func ExampleHandler() {
	h := service.Handler(service.Config{
		Tree:     func() service.Tree { return lamp{on: true} },
		Act:      func(context.Context, string, []byte) error { return nil },
		Accounts: func() []service.Account { return []service.Account{{Name: "u", Password: "p", Role: service.ReadOnly}} },
	})
	r := httptest.NewRequest(http.MethodGet, "/redfish/v1/Chassis/1?$select=LocationIndicatorActive", nil)
	r.SetBasicAuth("u", "p")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	fmt.Println(w.Code, w.Body)
	// Output: 200 {"@odata.id":"/redfish/v1/Chassis/1","@odata.type":"#Chassis.v1_27_0.Chassis","LocationIndicatorActive":true}
}
