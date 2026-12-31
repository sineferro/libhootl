// SPDX-License-Identifier: BSD-3-Clause

package ubootenv_test

import (
	"fmt"

	"github.com/sineferro/libhootl/firmware/ubootenv"
)

func Example() {
	region, err := ubootenv.Write(ubootenv.Vars{{Name: "bootdelay", Value: "2"}, {Name: "bootcmd", Value: "run kernel"}}, 4096)
	if err != nil {
		panic(err)
	}
	have, ok := ubootenv.Read(region)
	if !ok {
		panic("the CRC does not hold")
	}
	changed := ubootenv.Merge(have, []ubootenv.Var{{Name: "bootdelay", Value: "0"}})
	fmt.Println(len(region), changed, changed.Size())
	// Output: 4096 [{bootdelay 0} {bootcmd run kernel}] 36
}
