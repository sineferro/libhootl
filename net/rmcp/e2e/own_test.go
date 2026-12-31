// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/net/rmcp"
	"github.com/sineferro/libhootl/net/rmcp/rmcptest"
)

// The controller of these tests serves the console of rmcptest too, over a real socket. Where this passes and ipmitool fails,
// both ends of the library have the same mistake, or ipmitool has one of its own.
func TestOwnConsole(t *testing.T) {
	const bmcKey = "key-of-the-bmc"
	c := serve(t, &controller{suites: spoken, bmc: key(t, bmcKey), most: ipmi.PrivilegeOperator, prompt: "login: "})
	ctx, cancel := context.WithTimeout(context.Background(), failsafe)
	defer cancel()
	conn, err := net.Dial("udp", c.conn.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	console := rmcptest.New(conn, clock.Real(), []byte("seed"))
	defer console.Close()

	var records []byte
	for _, id := range spoken {
		s, _ := rmcp.LookupSuite(id)
		records = s.AppendRecord(records)
	}
	if got, err := console.CipherSuites(ctx); err != nil || !bytes.Equal(got, records) {
		t.Errorf("the suites are % x, %v", got, err)
	}
	for _, id := range spoken {
		t.Run(fmt.Sprint(id), func(t *testing.T) {
			suite, _ := rmcp.LookupSuite(id)
			login := rmcptest.Login{Suite: suite, Role: 0x13, User: user, Password: password, BMCKey: bmcKey}
			s, err := console.Login(ctx, login)
			if err != nil {
				t.Fatal(err)
			}
			if level, err := s.SetPrivilege(ctx, ipmi.PrivilegeOperator); level != ipmi.PrivilegeOperator || err != nil {
				t.Errorf("the level is %d, %v", level, err)
			}
			if got, err := s.Command(ctx, oem, 1, 1, 2, 3); err != nil || !bytes.Equal(got.Data, []byte{1, 2, 3}) {
				t.Errorf("a command gives % x, %v", got.Data, err)
			}
			sol, err := s.Activate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := sol.Read(ctx); got != c.prompt || err != nil {
				t.Errorf("the host says %q, %v", got, err)
			}
			if got, err := sol.Type(ctx, "x"); got.Accepted != 1 || err != nil {
				t.Errorf("a key gives %+v, %v", got, err)
			}
			if err := errors.Join(sol.Deactivate(ctx), s.Close(ctx)); err != nil {
				t.Error(err)
			}
			login.Role = 0x14
			var status rmcptest.StatusError
			if _, err := console.Login(ctx, login); !errors.As(err, &status) || status.Status != rmcp.StatusUnauthorizedRole {
				t.Errorf("a level over the user's gives %v", err)
			}
			login.Role, login.Password = 0x13, "wrong-password"
			if _, err := console.Login(ctx, login); (err == nil) != (id == 0) {
				t.Errorf("a wrong password gives %v", err)
			}
		})
	}
	if got, want := c.keys(), bytes.Repeat([]byte("x"), len(spoken)); got != string(want) {
		t.Errorf("the host read %q", got)
	}
}
