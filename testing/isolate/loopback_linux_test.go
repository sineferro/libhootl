// SPDX-License-Identifier: BSD-3-Clause

package isolate_test

import (
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/testing/isolate"
)

func TestLoopbackIsOnesOwn(t *testing.T) {
	seen := map[netip.Addr]bool{netip.MustParseAddr("127.0.0.1"): true}
	for range 600 { // over two borders of 256
		at := netip.MustParseAddrPort(isolate.Loopback())
		a := at.Addr()
		if last := a.As4()[3]; !a.IsLoopback() || seen[a] || last == 0 || last == 255 {
			t.Fatalf("drew %s after %d others", a, len(seen)-1)
		}
		seen[a] = true
	}
}

func TestLoopbackIsThatOfOneProcess(t *testing.T) {
	const asked = "LOOPBACK_OF_ANOTHER_PROCESS"
	if os.Getenv(asked) != "" {
		_, _ = os.Stdout.WriteString("<" + isolate.Loopback() + ">")
		return
	}
	seen := map[string]bool{}
	for range 2 {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestLoopbackIsThatOfOneProcess$")
		cmd.Env = append(os.Environ(), asked+"=1", "GORACE=atexit_sleep_ms=0")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		_, at, _ := strings.Cut(string(out), "<")
		at, _, _ = strings.Cut(at, ">")
		if !strings.HasSuffix(at, ":0") || seen[at] {
			t.Errorf("a process draws %q, and others drew %v", at, seen)
		}
		seen[at] = true
	}
}
