// SPDX-License-Identifier: BSD-3-Clause

package watch

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A wrong value is named by its variable, and never quoted.
func TestSwitches(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.pem")
	if err := os.WriteFile(empty, []byte("no certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	const url = "https://above.example.invalid:7443/v0/ended?enclosure=gpu-1"
	for _, c := range []struct {
		env   map[string]string
		on    bool
		wrong string // the variable that the error names, "" if all is right
	}{
		{env: map[string]string{}},
		{env: map[string]string{"TELL": "", "TELL_TOKEN": "", "SENTRY_DSN": "", "SENTRY_ENVIRONMENT": "lab"}},
		{env: map[string]string{"TELL": url, "TELL_TOKEN": token}, on: true},
		{env: map[string]string{"TELL": "http://127.0.0.1/x", "TELL_TOKEN": token}, on: true},
		{env: map[string]string{"TELL": "http://[::1]:80/x", "TELL_TOKEN": token}, on: true},
		{env: map[string]string{"SENTRY_DSN": dsn, "SENTRY_ENVIRONMENT": "test"}, on: true},
		{env: map[string]string{"SENTRY_DSN": "http://k@127.0.0.1:9/pre/7", "SENTRY_ENVIRONMENT": "program"}, on: true},
		{env: map[string]string{"TELL": url}, wrong: "TELL_TOKEN"},
		{env: map[string]string{"TELL": url, "TELL_TOKEN": "short-secret"}, wrong: "TELL_TOKEN"},
		{env: map[string]string{"TELL": url, "TELL_TOKEN": token + "\nX: y"}, wrong: "TELL_TOKEN"},
		{env: map[string]string{"TELL_TOKEN": token}, wrong: "TELL_TOKEN"},
		{env: map[string]string{"TELL_CA": empty}, wrong: "TELL_CA"},
		{env: map[string]string{"TELL": url, "TELL_TOKEN": token, "TELL_CA": empty}, wrong: "TELL_CA"},
		{env: map[string]string{"TELL": url, "TELL_TOKEN": token, "TELL_CA": filepath.Join(dir, "none")}, wrong: "TELL_CA"},
		{env: map[string]string{"TELL": "http://127.0.0.1/x", "TELL_TOKEN": token, "TELL_CA": empty}, wrong: "TELL_CA"},
		{env: map[string]string{"TELL": "http://above.example.invalid/x", "TELL_TOKEN": token}, wrong: "TELL"},
		{env: map[string]string{"TELL": "ftp://secret-place/x", "TELL_TOKEN": token}, wrong: "TELL"},
		{env: map[string]string{"TELL": "https://user:secret@host/x", "TELL_TOKEN": token}, wrong: "TELL"},
		{env: map[string]string{"TELL": "https://host/x#secret", "TELL_TOKEN": token}, wrong: "TELL"},
		{env: map[string]string{"TELL": "secret-place", "TELL_TOKEN": token}, wrong: "TELL"},
		{env: map[string]string{"SENTRY_DSN": "https://sentry.example.invalid/7"}, wrong: "SENTRY_DSN"},
		{env: map[string]string{"SENTRY_DSN": "https://public@sentry.example.invalid/"}, wrong: "SENTRY_DSN"},
		{env: map[string]string{"SENTRY_DSN": "http://public@sentry.example.invalid/7"}, wrong: "SENTRY_DSN"},
		{env: map[string]string{"SENTRY_ENVIRONMENT": "secret-place"}, wrong: "SENTRY_ENVIRONMENT"},
	} {
		for _, name := range []string{"TELL", "TELL_TOKEN", "TELL_CA", "SENTRY_DSN", "SENTRY_ENVIRONMENT"} {
			t.Setenv("MY_TOOL_"+name, c.env[name])
		}
		_, on, err := read("my-tool")
		said := ""
		if err != nil {
			said = err.Error()
		}
		if on != c.on || (c.wrong == "") != (err == nil) || err != nil && !strings.HasPrefix(said, "MY_TOOL_"+c.wrong+" ") ||
			strings.Contains(said, "secret") || strings.Contains(said, token) {
			t.Errorf("%v: on %t, %q; want %t and %q", c.env, on, said, c.on, c.wrong)
		}
	}
}

// capture returns what f writes to stderr.
func capture(t *testing.T, f func()) string {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = write
	defer func() { os.Stderr = old }()
	f()
	write.Close()
	b, err := io.ReadAll(read)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWrongSwitch(t *testing.T) {
	t.Setenv("LAMP_TELL", "secret-place")
	code, ran := 0, false
	said := capture(t, func() { code = Run("lamp", "", func() (int, error) { ran = true; return 0, nil }) })
	if code != 2 || ran || !strings.HasPrefix(said, "lamp: LAMP_TELL ") || strings.Contains(said, "secret") {
		t.Errorf("code %d, ran %t, said %q", code, ran, said)
	}
}

// The end of process 1 ends the watcher with it, so there must be no word that somebody will be told.
func TestProcessOne(t *testing.T) {
	defer func(was func() int) { pid = was }(pid)
	pid = func() int { return 1 }
	t.Setenv("LAMP_TELL", "https://above.example.invalid/x")
	t.Setenv("LAMP_TELL_TOKEN", token)
	code := 0
	said := capture(t, func() { code = Run("lamp", "", func() (int, error) { return 8, nil }) })
	if code != 8 || said != "lamp: it is process 1 of its container, so nobody is told how it ends\n" {
		t.Errorf("code %d, said %q", code, said)
	}
}

func TestHelp(t *testing.T) {
	help := Help("my-tool")
	for _, name := range []string{"MY_TOOL_TELL ", "MY_TOOL_TELL_TOKEN ", "MY_TOOL_TELL_CA ", "MY_TOOL_SENTRY_DSN ",
		"MY_TOOL_SENTRY_ENVIRONMENT "} {
		if !strings.Contains(help, "\n  "+name) {
			t.Errorf("the help has no %s:\n%s", name, help)
		}
	}
	if strings.Contains(help, "NAME_") {
		t.Error(help)
	}
}
