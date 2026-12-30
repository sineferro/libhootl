// SPDX-License-Identifier: BSD-3-Clause

package wholefile_test

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/files/wholefile"
)

type writer func(string, func(*os.File) error) error

func gives(text string, err error) func(*os.File) error {
	return func(w *os.File) error {
		_, werr := io.WriteString(w, text)
		return errors.Join(werr, err)
	}
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// has fails the test unless the directory has exactly these files.
func has(t *testing.T, dir string, names ...string) {
	t.Helper()
	all, err := os.ReadDir(dir)
	must(t, err)
	var are []string
	for _, e := range all {
		are = append(are, e.Name())
	}
	if !slices.Equal(are, slices.Sorted(slices.Values(names))) {
		t.Errorf("the directory has %q, want %q", are, names)
	}
}

func reads(t *testing.T, path, want string) {
	t.Helper()
	if is, err := os.ReadFile(path); err != nil || string(is) != want {
		t.Errorf("%s has %.60q, %v, want %.60q", filepath.Base(path), is, err, want)
	}
}

// in turns a function that takes a root and a name into one that takes a path. The file is two levels below the root.
func in(form func(*os.Root, string, func(*os.File) error) error) writer {
	return func(path string, write func(*os.File) error) error {
		dir, name := filepath.Split(path)
		root, err := os.OpenRoot(filepath.Dir(filepath.Clean(dir)))
		if err != nil {
			return err
		}
		defer root.Close()
		return form(root, filepath.Join(filepath.Base(dir), name), write)
	}
}

func TestNewAndReplace(t *testing.T) {
	broken := errors.New("broken")
	for _, c := range []struct {
		name  string
		fresh bool
		has   string // the file before, "" for none
		err   error  // what write ends with
		want  error
		then  string
	}{
		{"new", true, "", nil, nil, "text"},
		{"new, and one is there", true, "old", nil, fs.ErrExist, "old"},
		{"new, and write fails", true, "", broken, broken, ""},
		{"replace", false, "old", nil, nil, "text"},
		{"replace, and none is there", false, "", nil, nil, "text"},
		{"replace, and write fails", false, "old", broken, broken, "old"},
	} {
		forms := map[string]writer{"by a path": wholefile.Replace, "in a root": in(wholefile.ReplaceIn)}
		if c.fresh {
			forms = map[string]writer{"by a path": wholefile.New, "in a root": in(wholefile.NewIn)}
		}
		for form, put := range forms {
			// The longest possible name leaves no room to add something for the temporary file.
			for _, name := range []string{"file", strings.Repeat("n", 255), "n" + strings.Repeat("\u00e9", 127)} {
				t.Run(fmt.Sprintf("%s, %s, %d bytes", c.name, form, len(name)), func(t *testing.T) {
					dir := t.TempDir()
					path := filepath.Join(dir, name)
					if c.has != "" {
						must(t, os.WriteFile(path, []byte(c.has), 0o600))
					}
					asked := false
					err := put(path, func(w *os.File) error { asked = true; return gives("text", c.err)(w) })
					if !errors.Is(err, c.want) || asked == errors.Is(c.want, fs.ErrExist) {
						t.Errorf("it gives %v, want %v, and has asked for the text: %v", err, c.want, asked)
					}
					if errors.Is(err, fs.ErrExist) && !strings.Contains(err.Error(), name) {
						t.Errorf("%v does not name the file", err)
					}
					if c.then == "" {
						has(t, dir)
						return
					}
					has(t, dir, name)
					reads(t, path, c.then)
					if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
						t.Errorf("its mode is %v, %v", fi.Mode(), err)
					}
				})
			}
		}
	}
}

// If somebody else makes the file while New is writing, that file stays.
func TestNewLosesToAnother(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	err := wholefile.New(path, func(w *os.File) error { return wholefile.New(path, gives("first", nil)) })
	if !errors.Is(err, fs.ErrExist) {
		t.Errorf("it gives %v", err)
	}
	reads(t, path, "first")
	has(t, dir, "file")
}

func TestWhatCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "taken"), 0o700))
	must(t, os.Mkdir(filepath.Join(dir, "in"), 0o700))
	must(t, os.WriteFile(filepath.Join(dir, "in", "file"), nil, 0o600))
	must(t, os.Symlink("..", filepath.Join(dir, "in", "out")))
	root, err := os.OpenRoot(filepath.Join(dir, "in"))
	must(t, err)
	defer root.Close()
	for name, put := range map[string]func() error{
		"no directory":            func() error { return wholefile.Replace(filepath.Join(dir, "none", "file"), gives("", nil)) },
		"a directory in place":    func() error { return wholefile.Replace(filepath.Join(dir, "taken"), gives("", nil)) },
		"no name":                 func() error { return wholefile.Replace(dir+"/taken/", gives("", nil)) },
		"no name for a new one":   func() error { return wholefile.New(dir+"/taken/", gives("", nil)) },
		"out of the root":         func() error { return wholefile.ReplaceIn(root, "../file", gives("", nil)) },
		"out of the root, by .. ": func() error { return wholefile.NewIn(root, "..", gives("", nil)) },
		"out by a link":           func() error { return wholefile.NewIn(root, "out/file", gives("", nil)) },
	} {
		if err := put(); err == nil {
			t.Errorf("%s: it gives no error", name)
		}
	}
	has(t, dir, "taken", "in")
	has(t, filepath.Join(dir, "taken"))
	has(t, filepath.Join(dir, "in"), "file", "out")
}

func TestANameTooLongIsToldBeforeTheText(t *testing.T) {
	for form, put := range map[string]writer{"New": wholefile.New, "Replace": wholefile.Replace, "NewIn": in(wholefile.NewIn),
		"ReplaceIn": in(wholefile.ReplaceIn)} {
		asked := false
		err := put(filepath.Join(t.TempDir(), strings.Repeat("n", 256)), func(*os.File) error { asked = true; return nil })
		if !errors.Is(err, syscall.ENAMETOOLONG) || asked {
			t.Errorf("%s gives %v, and has asked for the text: %v", form, err, asked)
		}
	}
}

// If the directory cannot be read, its names cannot be written to the disk.
func TestInADirectoryThatCannotBeRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every directory")
	}
	dir := t.TempDir()
	for name, put := range map[string]writer{"new": wholefile.New, "replace": wholefile.Replace,
		"new in a root": in(wholefile.NewIn)} {
		must(t, os.Chmod(dir, 0o300))
		err := put(filepath.Join(dir, "file"), gives("text", nil))
		must(t, os.Chmod(dir, 0o700))
		if err == nil {
			t.Errorf("%s: it gives no error", name)
		}
		has(t, dir)
	}
}

func TestErrorsNameTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	must(t, os.Mkdir(path, 0o700))
	if err := wholefile.Replace(path, gives("", nil)); err == nil || !strings.HasPrefix(err.Error(), path+": ") {
		t.Errorf("by a path it is %v", err)
	}
	root, err := os.OpenRoot(dir)
	must(t, err)
	defer root.Close()
	if err := wholefile.ReplaceIn(root, "file", gives("", nil)); err == nil || strings.Contains(err.Error(), dir) {
		t.Errorf("in a root it is %v", err)
	}
	broken := errors.New("broken")
	if err := wholefile.Replace(path, func(*os.File) error { return broken }); err != broken {
		t.Errorf("of the text it is %v", err)
	}
}

// Each writer has a temporary file of its own, and does not take the file of a running writer for an abandoned one.
func TestSeveralAtOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	first, second := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- wholefile.Replace(path, func(w *os.File) error {
			_, err := io.WriteString(w, "slow ")
			close(first)
			<-second
			return errors.Join(err, gives("text", nil)(w))
		})
	}()
	<-first
	err := wholefile.Replace(path, func(w *os.File) error {
		has(t, dir, ".file.tmp", ".file.tmp1")
		return gives("quick text", nil)(w)
	})
	has(t, dir, ".file.tmp", "file")
	reads(t, path, "quick text")
	close(second)
	if err := errors.Join(err, <-done); err != nil {
		t.Fatal(err)
	}
	has(t, dir, "file")
	reads(t, path, "slow text")
}

func TestManyAtOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	text := func(n int) string { return strings.Repeat(string(rune('a'+n)), 1000+n) }
	var all sync.WaitGroup
	for n := range 8 {
		all.Go(func() {
			for range 25 {
				if err := wholefile.Replace(path, gives(text(n), nil)); err != nil {
					t.Error(err)
				}
				b, err := os.ReadFile(path)
				if err != nil || len(b) < 1000 || string(b) != text(int(b[0]-'a')) {
					t.Errorf("the file has %d bytes that nobody wrote so, %v", len(b), err)
				}
			}
		})
	}
	all.Wait()
	has(t, dir, "file")
}

// The test binary acts as another program that writes the file at this path. It either stops in the middle of the first write, or
// writes again and again, and says a line each time.
const (
	path = "WHOLEFILE_TEST_PATH"
	mode = "WHOLEFILE_TEST_MODE"
)

func TestMain(m *testing.M) {
	at := os.Getenv(path)
	switch os.Getenv(mode) {
	case "stop":
		fmt.Println(wholefile.Replace(at, func(w *os.File) error {
			err := gives("half of a", nil)(w)
			fmt.Println("half")
			_, _ = io.Copy(io.Discard, os.Stdin)
			return err
		}))
	case "again":
		for {
			if err := wholefile.Replace(at, gives(sameLetter(os.Getpid()), nil)); err != nil {
				fmt.Println(err)
				os.Exit(1)
			}
			fmt.Println("whole")
		}
	default:
		os.Exit(m.Run())
	}
}

const long = 200_000

func sameLetter(n int) string { return strings.Repeat(string(rune('a'+n%26)), long) }

// program is another program that writes the file.
type program struct {
	*exec.Cmd
	says *bufio.Reader
}

func starts(t *testing.T, does, at string) *program {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), path+"="+at, mode+"="+does)
	_, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return &program{cmd, bufio.NewReader(out)}
}

func (p *program) line(t *testing.T, want string) {
	t.Helper()
	if line, err := p.says.ReadString('\n'); err != nil || line != want+"\n" {
		t.Errorf("the other program says %q, %v, want %q", line, err, want)
	}
}

func (p *program) kill(t *testing.T) {
	t.Helper()
	if err := p.Process.Kill(); err != nil {
		t.Error(err)
	}
	_ = p.Wait()
}

func TestAfterAKill(t *testing.T) {
	dir := t.TempDir()
	at := filepath.Join(dir, "file")
	for range 3 {
		p := starts(t, "stop", at)
		p.line(t, "half")
		p.kill(t)
		has(t, dir, filepath.Base(wholefile.Temp(at)))
	}
	must(t, wholefile.New(at, gives("text", nil)))
	has(t, dir, "file")
	reads(t, at, "text")
}

// The files of all killed writers go, whatever their numbers. That of a writer that still runs stays.
func TestAfterSomeOfSeveralAreKilled(t *testing.T) {
	dir := t.TempDir()
	at := filepath.Join(dir, "file")
	var all []*program
	for range 5 {
		p := starts(t, "stop", at)
		p.line(t, "half")
		all = append(all, p)
	}
	for _, n := range []int{0, 1, 4} {
		all[n].kill(t)
	}
	other := []string{".file.tmp01", ".file.tmpx", ".file2.tmp", "file.tmp1"}
	for _, name := range other {
		must(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	}
	must(t, wholefile.Replace(at, gives("text", nil)))
	has(t, dir, append(other, "file", ".file.tmp2", ".file.tmp3")...)
	all[2].kill(t)
	all[3].kill(t)
	must(t, wholefile.Replace(at, gives("text", nil)))
	has(t, dir, append(other, "file")...)
}

// Eight programs write one file and are killed at any point, again and again. Who reads the file always finds it whole.
func TestKilledAtAnyTime(t *testing.T) {
	const writers, kills = 8, 12
	dir := t.TempDir()
	at := filepath.Join(dir, "file")
	must(t, wholefile.New(at, gives(sameLetter(0), nil)))
	done := make(chan struct{})
	var all sync.WaitGroup
	for n := range writers {
		all.Go(func() {
			for k := range kills {
				p := starts(t, "again", at)
				for range 1 + (n+k)%5 {
					p.line(t, "whole")
				}
				p.kill(t)
			}
		})
	}
	go func() { defer close(done); all.Wait() }()
	for over := false; !over; {
		select {
		case <-done:
			over = true
		default:
		}
		b, err := os.ReadFile(at)
		if err != nil || len(b) != long || strings.Count(string(b), string(b[:1])) != long {
			t.Fatalf("the file has %d bytes that nobody wrote so, %v", len(b), err)
		}
	}
	must(t, wholefile.Replace(at, gives("text", nil)))
	has(t, dir, "file")
}

// If New is killed at its very end, the same file has both names.
func TestWhatWasLeftIsNotWrittenTo(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	must(t, os.WriteFile(path, []byte("old"), 0o600))
	must(t, os.Link(path, wholefile.Temp(path)))
	old, err := os.Open(path)
	must(t, err)
	defer old.Close()
	must(t, wholefile.Replace(path, gives("text", nil)))
	if b, err := io.ReadAll(old); string(b) != "old" || err != nil {
		t.Errorf("who had the old file open reads %q, %v", b, err)
	}
	has(t, dir, "file")
	reads(t, path, "text")
}

// Something at the temporary name that is not an abandoned file is not touched.
func TestInTheWay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	must(t, os.WriteFile(filepath.Join(dir, "other"), []byte("other"), 0o600))
	must(t, os.Symlink("other", wholefile.Temp(path)))
	must(t, os.Mkdir(wholefile.Temp(path)+"1", 0o700))
	must(t, syscall.Mkfifo(wholefile.Temp(path)+"2", 0o600))
	reader, err := os.OpenFile(wholefile.Temp(path)+"2", os.O_RDONLY|syscall.O_NONBLOCK, 0) // else no writer can open it
	must(t, err)
	defer reader.Close()
	must(t, wholefile.Replace(path, gives("text", nil)))
	has(t, dir, "file", "other", ".file.tmp", ".file.tmp1", ".file.tmp2")
	reads(t, path, "text")
	reads(t, filepath.Join(dir, "other"), "other")
}

// A writer may leave holes, and may not close the file.
func TestTheFileThatIsWritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	must(t, wholefile.New(path, func(f *os.File) error {
		_, err := f.WriteAt([]byte("end"), 5)
		return errors.Join(err, f.Truncate(10))
	}))
	reads(t, path, "\x00\x00\x00\x00\x00end\x00\x00")
	if err := wholefile.Replace(path, (*os.File).Close); !errors.Is(err, fs.ErrClosed) {
		t.Errorf("after a close it gives %v", err)
	}
	has(t, dir, "file")
	reads(t, path, "\x00\x00\x00\x00\x00end\x00\x00")
}

func TestAPanicLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic is gone")
			}
		}()
		_ = wholefile.New(filepath.Join(dir, "file"), func(*os.File) error { panic("broken") })
	}()
	has(t, dir)
}

func TestReplaceALink(t *testing.T) {
	dir := t.TempDir()
	path, other := filepath.Join(dir, "link"), filepath.Join(dir, "other")
	must(t, os.WriteFile(other, []byte("old"), 0o600))
	must(t, os.Symlink("other", path))
	must(t, wholefile.Replace(path, func(f *os.File) error { _, err := f.WriteString("new"); return err }))
	if is, err := os.Lstat(path); err != nil || !is.Mode().IsRegular() {
		t.Errorf("the link became %v, %v", is.Mode(), err)
	}
	for at, want := range map[string]string{path: "new", other: "old"} {
		if got, err := os.ReadFile(at); err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v; want %q", filepath.Base(at), got, err, want)
		}
	}
}

func TestTemp(t *testing.T) {
	for name, want := range map[string]string{"file": ".file.tmp", "a/b/file": "a/b/.file.tmp", "/file": "/.file.tmp",
		strings.Repeat("n", 251):            "." + strings.Repeat("n", 250) + ".tmp",
		"n" + strings.Repeat("\u00e9", 126): ".n" + strings.Repeat("\u00e9", 124) + ".tmp"} {
		if is := wholefile.Temp(name); is != want {
			t.Errorf("of %q it is %q, want %q", name, is, want)
		}
	}
}
