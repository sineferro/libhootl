// SPDX-License-Identifier: BSD-3-Clause

package dirlock_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/sineferro/libhootl/files/dirlock"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type take func(dir string) (*dirlock.Held, error)

var kinds = map[string]take{"locked": dirlock.Lock, "shared": dirlock.Share}

func TestSecondHolder(t *testing.T) {
	for _, c := range []struct {
		first, second string
		refused       bool
	}{{"locked", "locked", true}, {"locked", "shared", true}, {"shared", "locked", true}, {"shared", "shared", false}} {
		t.Run(fmt.Sprintf("%s, then %s", c.first, c.second), func(t *testing.T) {
			dir := t.TempDir()
			first, err := kinds[c.first](dir)
			must(t, err)
			second, err := kinds[c.second](dir)
			if errors.Is(err, dirlock.ErrHeld) != c.refused || (err != nil) != c.refused || (second == nil) != c.refused {
				t.Fatalf("the second has %v, %v; want it refused as held: %v", second, err, c.refused)
			}
			if c.refused && !strings.Contains(err.Error(), dir) {
				t.Errorf("%q does not name the directory", err)
			}
			must(t, first.Close())
			if second != nil {
				must(t, second.Close())
			}
			again, err := dirlock.Lock(dir)
			must(t, err)
			must(t, again.Close())
			if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
				t.Errorf("the locks left %v in the directory (%v)", left, err)
			}
		})
	}
}

// A problem with the directory is not reported as ErrHeld.
func TestNoDirectory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	must(t, os.WriteFile(file, nil, 0o600))
	for name, take := range kinds {
		if _, err := take(filepath.Join(dir, "none")); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, dirlock.ErrHeld) {
			t.Errorf("%s: a directory that is not there gave %v", name, err)
		}
		if h, err := take(file); err == nil || errors.Is(err, dirlock.ErrHeld) {
			t.Errorf("%s: a file gave %v, %v", name, h, err)
		}
	}
}

// A second Close must not close a new file that has got the same descriptor.
func TestCloseTwice(t *testing.T) {
	first, err := dirlock.Lock(t.TempDir())
	must(t, err)
	must(t, first.Close())
	dir := t.TempDir()
	second, err := dirlock.Lock(dir)
	must(t, err)
	defer second.Close()
	must(t, first.Close())
	if _, err := dirlock.Lock(dir); !errors.Is(err, dirlock.ErrHeld) {
		t.Errorf("a lock closed twice let another go: %v", err)
	}
}

// The directory stays locked even if nobody refers to the value any more.
func TestHeldWithoutAReference(t *testing.T) {
	dir := t.TempDir()
	_, err := dirlock.Lock(dir)
	must(t, err)
	for range 3 {
		runtime.GC()
	}
	if _, err := dirlock.Lock(dir); !errors.Is(err, dirlock.ErrHeld) {
		t.Errorf("the lock went with the reference: %v", err)
	}
}

func TestOneOfManyHasIt(t *testing.T) {
	dir := t.TempDir()
	for range 50 {
		var got [8]*dirlock.Held
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() {
				var err error
				if got[i], err = dirlock.Lock(dir); err != nil && !errors.Is(err, dirlock.ErrHeld) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		have := 0
		for _, h := range got {
			if h != nil {
				have++
				must(t, h.Close())
			}
		}
		if have != 1 {
			t.Fatalf("%d of them have the directory, want one", have)
		}
	}
}
