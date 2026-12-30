// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sineferro/libhootl/net/rmcp"
)

// failsafe ends what hangs. No test that passes waits for it.
const failsafe = time.Minute

// spoken is the cipher suites that both ipmitool and rmcp compute.
var spoken = []uint8{0, 1, 2, 3, 6, 7, 8, 15, 16, 17}

func program(t *testing.T) string {
	t.Helper()
	name := os.Getenv("LIBHOOTL_IPMITOOL")
	if name == "" {
		name = "ipmitool"
		if _, err := exec.LookPath(name); err != nil {
			const why = "LIBHOOTL_IPMITOOL is not set, and there is no ipmitool in the PATH"
			if os.Getenv("LIBHOOTL_E2E") == "required" {
				t.Fatal(why)
			}
			t.Skip(why)
		}
	}
	return name
}

// tool is ipmitool as the user of a controller, with a password and more arguments. It has no terminal.
func (c *controller) tool(t *testing.T, secret string, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), failsafe)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, program(t), append([]string{"-I", "lanplus", "-H", "127.0.0.1", "-p", strconv.Itoa(c.port()),
		"-U", user, "-E"}, args...)...)
	cmd.Env = []string{"HOME=" + t.TempDir(), "LC_ALL=C", "TZ=UTC", "IPMI_PASSWORD=" + secret}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

func prints(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	out, err := cmd.Output()
	if err != nil {
		var failed *exec.ExitError
		errors.As(err, &failed)
		t.Fatalf("ipmitool %q: %v, %+v", cmd.Args[1:], err, failed)
	}
	return string(out)
}

// refused fails unless ipmitool gets no session.
func (c *controller) refused(t *testing.T, why, secret string, args ...string) {
	t.Helper()
	before := len(c.opened())
	out, err := c.tool(t, secret, append([]string{"-R", "1", "-N", "1"}, append(args, "raw", "6", "1")...)...).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "Unable to establish") {
		t.Errorf("%s: ipmitool ends with %v and %q, want no session", why, err, out)
	}
	if secret != password && len(c.opened()) != before {
		t.Errorf("%s: a session was opened", why)
	}
}

func TestCipherSuites(t *testing.T) {
	program(t)
	for _, id := range spoken {
		t.Run(fmt.Sprint(id), func(t *testing.T) {
			c := serve(t, &controller{suites: spoken})
			suite := []string{"-C", fmt.Sprint(id)}
			// Payloads that fill the last block of the encryption and the last word of the packet, and those that do not.
			for n := range 20 {
				data := bytes.Repeat([]byte{0xa5}, n)
				args := append(slices.Clone(suite), "raw", "0x30", "1")
				for _, b := range data {
					args = append(args, fmt.Sprintf("%#x", b))
				}
				said := strings.Join(strings.Fields(prints(t, c.tool(t, password, args...))), "")
				if got, err := hex.DecodeString(said); err != nil || !bytes.Equal(got, data) {
					t.Errorf("%d bytes come back as %q", n, said)
				}
			}
			for _, s := range c.opened() {
				if s.hand.Suite.ID != id {
					t.Errorf("the session has the suite %d", s.hand.Suite.ID)
				}
			}
			if id != 0 { // which authenticates nobody
				c.refused(t, "a wrong password", "wrong-password", suite...)
			}
		})
	}
}

func TestSuiteOfTheControllersList(t *testing.T) {
	c := serve(t, &controller{suites: []uint8{1, 2, 6, 7, 3}}) // of more than one answer's length
	prints(t, c.tool(t, password, "raw", "6", "1"))
	if got := c.opened(); len(got) != 1 || got[0].hand.Suite.ID != 3 {
		t.Errorf("it opened %d sessions, want one of the suite 3", len(got))
	}
	c.refused(t, "a suite that the controller does not have", password, "-C", "17")
}

func TestKeyOfTheController(t *testing.T) {
	const secret = "key-of-the-bmc"
	c := serve(t, &controller{suites: spoken, bmc: key(t, secret)})
	for _, id := range []string{"3", "8", "17"} {
		prints(t, c.tool(t, password, "-C", id, "-k", secret, "raw", "6", "1"))
		c.refused(t, "no key", password, "-C", id)
		c.refused(t, "a wrong key", password, "-C", id, "-k", "another")
		c.refused(t, "a wrong password with the key", "wrong-password", "-C", id, "-k", secret)
	}
}

func TestPrivilegeLevels(t *testing.T) {
	c := serve(t, &controller{suites: spoken, most: rmcp.PrivilegeOperator})
	for name, level := range map[string]rmcp.Privilege{"USER": rmcp.PrivilegeUser, "OPERATOR": rmcp.PrivilegeOperator} {
		before := len(c.opened())
		prints(t, c.tool(t, password, "-C", "17", "-L", name, "raw", "6", "1"))
		if got := c.opened()[before:]; len(got) != 1 || got[0].hand.Role.Privilege() != level {
			t.Errorf("as %s it opened %d sessions, want one of the level %d", name, len(got), level)
		}
	}
	c.refused(t, "a level over the user's", password, "-C", "17", "-L", "ADMINISTRATOR")
}

func TestDevice(t *testing.T) {
	c := serve(t, &controller{suites: spoken})
	for line := range strings.Lines(prints(t, c.tool(t, password, "-C", "17", "mc", "info"))) {
		if label, value, _ := strings.Cut(line, ":"); strings.TrimSpace(label) == "Firmware Revision" {
			if got := strings.TrimSpace(value); got != "3.07" {
				t.Errorf("the firmware is %q, want 3.07", got)
			}
			return
		}
	}
	t.Error("mc info tells of no firmware")
}

func TestConsole(t *testing.T) {
	program(t)
	for _, id := range []string{"3", "17"} {
		t.Run(id, func(t *testing.T) {
			c := serve(t, &controller{suites: spoken, prompt: strings.Repeat("login: ", 30)})
			cmd := c.tool(t, password, "-C", id, "sol", "activate")
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var said []byte
			for b := make([]byte, 1<<10); !bytes.Contains(said, []byte(c.prompt)); {
				n, err := out.Read(b)
				said = append(said, b[:n]...)
				if err != nil {
					t.Fatalf("it printed %q, and %v", said, err)
				}
			}
			if _, err := io.WriteString(in, "root\r~."); err != nil { // which ends in what leaves the console
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, out)
			if err := cmd.Wait(); err != nil {
				t.Errorf("it ends with %v", err)
			}
			if got := c.keys(); got != "root\r" {
				t.Errorf("the host read %q", got)
			}
		})
	}
}
