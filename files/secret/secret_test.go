// SPDX-License-Identifier: BSD-3-Clause

package secret

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/files/bounded"
)

const good = "0123456789abcdef"

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func file(t testing.TB, text string, mode fs.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	must(t, os.WriteFile(path, []byte(text), 0o600))
	must(t, os.Chmod(path, mode))
	return path
}

func TestOwnersOnly(t *testing.T) {
	for _, c := range []struct {
		mode  fs.FileMode
		owner uint32
		want  bool
	}{
		{0o600, 1000, true}, {0o400, 1000, true}, {0o640, 0, true}, {0o440, 0, true},
		{0o640, 1000, false}, {0o660, 0, false}, {0o604, 0, false}, {0o644, 0, false}, {0o620, 0, false},
	} {
		if got := ownersOnly(c.mode, c.owner); got != c.want {
			t.Errorf("%v of %d: %v, want %v", c.mode, c.owner, got, c.want)
		}
	}
}

func TestRead(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe")
	must(t, syscall.Mkfifo(pipe, 0o600))
	link := filepath.Join(t.TempDir(), "link")
	must(t, os.Symlink(file(t, "four", 0o600), link)) // as Kubernetes has them
	for _, c := range []struct {
		name, path string
		insecure   bool
		want       error
	}{
		{"closed", file(t, "four", 0o600), false, nil},
		{"by a link", link, false, nil},
		{"open to others", file(t, "four", 0o644), false, ErrOpen},
		{"open to others, and that is accepted", file(t, "four", 0o644), true, nil},
		{"too long", file(t, "fives", 0o600), false, bounded.ErrTooLong},
		{"a pipe that nobody writes to", pipe, false, bounded.ErrNotRegular},
		{"a directory", t.TempDir(), true, bounded.ErrNotRegular},
		{"none", filepath.Join(t.TempDir(), "none"), false, fs.ErrNotExist},
	} {
		b, err := Files{TakeOpen: c.insecure}.Read(c.path, 4)
		if !errors.Is(err, c.want) || (string(b) == "four") != (c.want == nil) {
			t.Errorf("%s: %q, %v, want %v", c.name, b, err, c.want)
		}
	}
}

// Check gives what Read gives, and does not open the file.
func TestCheck(t *testing.T) {
	open, none := file(t, "four", 0o644), filepath.Join(t.TempDir(), "none")
	pipe := filepath.Join(t.TempDir(), "pipe")
	must(t, syscall.Mkfifo(pipe, 0o600))
	for _, path := range []string{file(t, "four", 0o600), pipe} {
		if err := (Files{}).Check(path); err != nil {
			t.Error(err)
		}
	}
	_, read := Files{}.Read(open, 4)
	if err := (Files{}).Check(open); !errors.Is(err, ErrOpen) || err.Error() != read.Error() {
		t.Errorf("Check says %v, and Read %v", err, read)
	}
	if err := (Files{}).Check(none); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("of no file: %v", err)
	}
	for _, path := range []string{open, none} {
		if err := (Files{TakeOpen: true}).Check(path); err != nil {
			t.Error(err)
		}
	}
}

func TestToken(t *testing.T) {
	for text, want := range map[string]error{good: nil, " " + good + "\n": nil, good[1:]: ErrToken, "": ErrToken,
		good + " " + good: ErrToken, good + "\x01": ErrToken, good + "\u00e9": ErrToken} {
		token, err := Files{}.Token(file(t, text, 0o600))
		if !errors.Is(err, want) || want == nil && token != good {
			t.Errorf("%q: %q, %v, want %v", text, token, err, want)
		}
		if err != nil && len(text) > 0 && strings.Contains(err.Error(), good[1:]) {
			t.Errorf("the refusal quotes the token: %v", err)
		}
	}
}

func TestOwnToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	got := make([]string, 8)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() {
			token, err := Files{}.OwnToken(path)
			if err != nil {
				t.Error(err)
			}
			got[i] = token
		})
	}
	wg.Wait()
	if got[0] == "" || len(slices.Compact(slices.Clone(got))) != 1 {
		t.Errorf("programs that start at once have the tokens %q", got)
	}
	if is, err := os.Stat(path); err != nil || is.Mode().Perm() != 0o600 {
		t.Errorf("the file has %v, %v", is.Mode(), err)
	}
	if _, err := (Files{}).OwnToken(file(t, "short", 0o600)); !errors.Is(err, ErrToken) {
		t.Errorf("a file that is there with no token gives %v", err)
	}
}

func TestTokens(t *testing.T) {
	var many strings.Builder
	for i := range MaxTokens {
		fmt.Fprintf(&many, "%s%d\n", good, i)
	}
	for _, c := range []struct {
		name, text string
		tokens     int
		says       string
	}{
		{"blank lines and comments", "# who reads\n\n" + good + "1\r\n  " + good + "2", 2, ""},
		{"none", "", 0, ""},
		{"as many as there may be", many.String(), MaxTokens, ""},
		{"one more", many.String() + good + "x", 0, "line 65: there are more than 64"},
		{"a short one", good + "1\nshort\n", 0, "line 2: a token has"},
		{"one twice", good + "1\n" + good + "1\n", 0, "line 2: an earlier line has this token"},
		{"one of another use", good, 0, "line 1: this token has another use"},
	} {
		tokens, err := Files{}.Tokens(file(t, c.text, 0o600), good)
		if len(tokens) != c.tokens || (err == nil) != (c.says == "") {
			t.Errorf("%s: %d tokens, %v", c.name, len(tokens), err)
		}
		if err != nil && (!errors.Is(err, ErrTokens) || !strings.Contains(err.Error(), c.says) ||
			strings.Contains(err.Error(), good) || strings.Contains(err.Error(), "short")) {
			t.Errorf("%s: it says %v, want %q and no token", c.name, err, c.says)
		}
	}
}

func FuzzTokens(f *testing.F) {
	for _, text := range []string{"", good, "# a\n" + good + "\n" + good, good + "\r\n\x00"} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		tokens, err := Files{}.Tokens(file(t, text, 0o600), good)
		for _, token := range tokens {
			if err != nil || CheckToken(token) != nil || token == good || !strings.Contains(text, token) {
				t.Errorf("%q gives %q, %v", text, tokens, err)
			}
		}
	})
}
