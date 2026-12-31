// SPDX-License-Identifier: BSD-3-Clause

package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const archived = "scripts/archived.txt"

func shell(t *testing.T, dir, script string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", append([]string{"-euc", script, "sh"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// repo makes a git repository with one commit, and changes it by a script.
func repo(t *testing.T, script string) string {
	t.Helper()
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, "") // so that it comes back behind the test
			os.Unsetenv(name)
		}
	}
	// The settings of whoever runs the test may sign tags, or hide untracked files.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("LC_ALL", "C") // the errors of git are compared
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "a")
		t.Setenv("GIT_"+who+"_EMAIL", "a@example.org")
		t.Setenv("GIT_"+who+"_DATE", "1700000000 +0000")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"go.mod":         "module example.org/m\n",
		".gitignore":     "/local/\n",
		".gitattributes": "/" + archived + " export-subst\n",
		archived:         "commit $Format:%H$\ntime $Format:%ct$\ntag $Format:%(describe:tags=true,match=v[0-9]*,exclude=*-*)$\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := shell(t, root, "git init -q && git add . && git commit -q -m one\n"+script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return root
}

// A test that runs from a hook of git gets variables that name the repository of the hook.
func TestRepositoryOfCaller(t *testing.T) {
	callers := filepath.Join(t.TempDir(), "callers")
	t.Setenv("GIT_DIR", callers)
	t.Setenv("GIT_INDEX_FILE", callers+".index")
	root := repo(t, "")
	if _, err := os.Stat(filepath.Join(root, ".git", "index")); err != nil {
		t.Error(err)
	}
	if left, _ := filepath.Glob(callers + "*"); left != nil {
		t.Errorf("it wrote %v", left)
	}
}

func version(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	script, err := filepath.Abs("version.sh")
	if err != nil {
		t.Fatal(err)
	}
	return shell(t, dir, `script=$1; shift; sh "$script" "$@"`, append([]string{script}, args...)...)
}

func TestVersion(t *testing.T) {
	const archive = "mkdir -p local/archive && git archive HEAD | tar -x -C local/archive"
	const another = " && git commit -q --allow-empty -m two"
	for name, c := range map[string]struct {
		script, dir, want string // COMMIT in want is the first seven characters of the commit
	}{
		"no tag":                         {"", ".", "COMMIT"},
		"a tag that is no version":       {"git tag latest && git tag vnext", ".", "COMMIT"},
		"a tag of the tools":             {"git tag tools/v1.2.0 && git tag v1.1.0", ".", "v1.1.0-COMMIT"},
		"a rehearsal":                    {"git tag v1.2.0-rc.9 && git tag v1.2.0-rc.10", ".", "v1.2.0-rc.10-COMMIT"},
		"a release after its rehearsals": {"git tag v1.2.0-rc.1 && git tag v1.2.0 && git tag v1.2.0-rc.2", ".", "v1.2.0-COMMIT"},
		"two releases":                   {"git tag v1.9.0 && git tag v1.10.0", ".", "v1.10.0-COMMIT"},
		"a commit after a release":       {"git tag v1.2.0" + another, ".", "COMMIT"},
		"an annotated tag":               {"git tag -a -m x v1.2.0", ".", "v1.2.0-COMMIT"},
		"a changed file":                 {"git tag v1.2.0 && echo >> go.mod", ".", "v1.2.0-COMMIT-dirty"},
		"a new file":                     {"echo > new.go", ".", "COMMIT-dirty"},
		"a new file that git may hide":   {"git config status.showUntrackedFiles no && echo > new.go", ".", "COMMIT-dirty"},
		"a file that git ignores":        {"mkdir local && echo > local/built", ".", "COMMIT"},
		"no file for archives":           {"git rm -q " + archived + " && git commit -q -m two", ".", "COMMIT"},
		"a longer short commit":          {"git config core.abbrev 12", ".", "COMMIT"},
		"a link to the repository":       {"mkdir local && ln -s .. local/link", "local/link", "COMMIT"},
		"an archive":                     {archive, "local/archive", "COMMIT"},
		"the archive of a release": {"git tag v1.2.0-rc.1 && git tag v1.2.0 && " + archive, "local/archive",
			"v1.2.0-COMMIT"},
		"the archive of a rehearsal":              {"git tag v1.2.0-rc.1 && " + archive, "local/archive", "COMMIT"},
		"the archive of a commit after a release": {"git tag v1.2.0" + another + " && " + archive, "local/archive", "COMMIT"},
	} {
		t.Run(name, func(t *testing.T) {
			root := repo(t, c.script)
			commit, err := shell(t, root, "git rev-parse HEAD | cut -c1-7")
			if err != nil {
				t.Fatal(commit, err)
			}
			want := strings.Replace(c.want, "COMMIT", commit, 1)
			if got, err := version(t, filepath.Join(root, c.dir)); err != nil || got != want {
				t.Errorf("the version is %s, %v, want %s", got, err, want)
			}
			if got, err := version(t, filepath.Join(root, c.dir), "--time"); err != nil || got != "1700000000" {
				t.Errorf("the time is %s, %v", got, err)
			}
		})
	}
}

func TestVersionRefuses(t *testing.T) {
	const copied = "mkdir -p local/copy/scripts && cp go.mod local/copy\n"
	const neither = "neither the root of a repository nor an archive"
	for name, c := range map[string]struct {
		script, dir string
		args        []string
		want        string
	}{
		"no module":                     {"mkdir local", "local", nil, "not the root of a module"},
		"source inside a repository":    {copied, "local/copy", nil, neither},
		"a file that git did not fill":  {copied + "cp " + archived + " local/copy/scripts", "local/copy", nil, neither},
		"a part of a commit":            {copied + "echo commit 0123456 > local/copy/" + archived, "local/copy", nil, neither},
		"a repository that git refuses": {"echo '[core' > .git/config", ".", nil, "bad config"},
		"an index that is broken":       {"echo x > .git/index", ".", nil, "index"},
		"a repository without a commit": {copied + "git init -q local/copy", "local/copy", nil, "Needed a single revision"},
		"an archive without the time": {copied + "git rev-parse HEAD | sed 's/^/commit /' > local/copy/" + archived, "local/copy",
			[]string{"--time"}, "has no time"},
		"another flag":  {"", ".", []string{"--tag"}, "usage"},
		"two arguments": {"", ".", []string{"--time", "x"}, "usage"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := version(t, filepath.Join(repo(t, c.script), c.dir), c.args...)
			if err == nil || !strings.Contains(got, c.want) {
				t.Errorf("%s, %v, want an error with %q", got, err, c.want)
			}
		})
	}
}
