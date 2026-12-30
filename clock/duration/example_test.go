// SPDX-License-Identifier: BSD-3-Clause

package duration_test

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/sineferro/libhootl/clock/duration"
)

func Example() {
	var lamp struct {
		OffAfter duration.Duration `json:"offAfter"`
	}
	if err := json.Unmarshal([]byte(`{"offAfter": "90m"}`), &lamp); err != nil {
		panic(err)
	}
	lamp.OffAfter = duration.Of(lamp.OffAfter.Duration + 30*time.Minute)
	b, err := json.Marshal(lamp)
	fmt.Println(string(b), err)
	// Output: {"offAfter":"2h"} <nil>
}
