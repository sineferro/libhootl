// SPDX-License-Identifier: BSD-3-Clause

package listen_test

import (
	"errors"
	"fmt"

	"github.com/sineferro/libhootl/net/listen"
)

func Example() {
	certificate := false
	if _, err := listen.At("0.0.0.0:8080", certificate); errors.Is(err, listen.ErrPublic) {
		fmt.Println("give a certificate, or an address of this computer alone")
	}

	l, err := listen.At("127.0.0.1:0", certificate)
	if err != nil {
		panic(err)
	}
	defer l.Close()
	fmt.Println(listen.Local(listen.Address(l)))
	// Output:
	// give a certificate, or an address of this computer alone
	// true
}
