// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/sineferro/libhootl/net/sentry/sentrytest"
)

const (
	nameVar = "WATCH_TEST_HOSTNAME" // the program names its computer, which it has for itself, and starts again
	refused = 77                    // its exit code if the system does not let it, which a panic's would hide
)

func init() {
	name := os.Getenv(nameVar)
	if name == "" {
		return
	}
	if err := unix.Sethostname([]byte(name)); errors.Is(err, syscall.EPERM) {
		os.Exit(refused)
	} else if err != nil {
		panic(err)
	}
	if err := os.Unsetenv(nameVar); err != nil {
		panic(err)
	}
	// The library asks for the name as its package is initialised.
	panic(syscall.Exec(os.Args[0], os.Args, os.Environ()))
}

// The library puts the name of the computer into every event that it makes.
func TestSentryHostName(t *testing.T) {
	s := sentrytest.Serve(t, "")
	c := as(t, "canaries", "LAMP_SENTRY_DSN="+s.DSN("7"), nameVar+"="+canary+"-host")
	c.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWUTS,
		UidMappings: []syscall.SysProcIDMap{{HostID: os.Getuid(), Size: 1}}}
	var stderr strings.Builder
	c.Stderr = &stderr
	err := c.Start()
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EACCES) {
		t.Skipf("this system does not let its users have a host name of their own: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	switch code := codeOf(t, c.Wait()); code {
	case 2:
	case refused:
		t.Skip("this system does not let a program name the computer that it has for itself")
	default:
		t.Fatalf("the program ends with %d: %.500s", code, &stderr)
	}
	select {
	case r := <-s.Got:
		if strings.Contains(r.Raw, canary) {
			t.Errorf("a canary is sent:\n%s", r.Raw)
		}
	case <-t.Context().Done():
		t.Fatal("nothing was sent")
	}
}
