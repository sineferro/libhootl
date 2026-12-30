// SPDX-License-Identifier: BSD-3-Clause

package listen_test

import (
	"errors"
	"testing"

	"github.com/sineferro/libhootl/net/listen"
)

func TestCheck(t *testing.T) {
	for _, c := range []struct {
		address string
		public  bool
		want    error
	}{
		{"127.0.0.1:80", false, nil},
		{"unix:/run/a.sock", false, nil},
		{"0.0.0.0:80", true, nil},
		{"0.0.0.0:80", false, listen.ErrPublic},
		{"localhost:80", true, listen.ErrAddress},
		{"unix:a", true, listen.ErrAddress},
	} {
		if err := listen.Check(c.address, c.public); !errors.Is(err, c.want) {
			t.Errorf("%s, %t: %v", c.address, c.public, err)
		}
	}
}
