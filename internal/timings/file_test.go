// SPDX-License-Identifier: BSD-3-Clause

package timings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// example returns the JSON file that a guide shows, as it is written there.
func example(t *testing.T, guide string) []byte {
	t.Helper()
	text, err := os.ReadFile("../../docs/guides/" + guide)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(string(text), "```json\n")
	block, _, closed := strings.Cut(rest, "```")
	if !found || !closed {
		t.Fatalf("%s shows no JSON file", guide)
	}
	return []byte(block)
}

func same(t *testing.T, guide string, got []byte) {
	t.Helper()
	var shown, made any
	if err := json.Unmarshal(example(t, guide), &shown); err != nil {
		t.Fatalf("%s: %v", guide, err)
	}
	if err := json.Unmarshal(got, &made); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(shown, made) {
		t.Errorf("%s shows another file than is written:\n%s", guide, got)
	}
}

// Another program reads these files by what the guides say of them.
func TestTheGuides(t *testing.T) {
	jobs := `{"jobs":[{"name":"unit / tests","workflow_name":"ci","started_at":"2026-05-01T10:00:00Z",` +
		`"completed_at":"2026-05-01T10:00:08Z","steps":[{"name":"make test","started_at":"2026-05-01T10:00:00Z",` +
		`"completed_at":"2026-05-01T10:00:07Z"}]}]}`
	run := build(t, jobs, [2]string{"unit-tests", stream("1 start p", "1 run p TestA", "1 run p TestA/one",
		"1 pause p TestA/one", "3 cont p TestA/one", "5 pass p TestA/one 2", "5 pass p TestA 3", "5 pass p - 5")},
		[2]string{"unit-tests", "no event\n"})
	same(t, "timings.md", run.JSON("0a1b2c3"))

	dir := writeAll(t, map[string]string{"net__wire.traces": traces("30ms p.read < testing.tRunner"),
		"base": traces("10ms p.read < testing.tRunner", "30ms p.old"), "bad.traces": "none\n"})
	p, err := BuildProfile([]Input{{"tests", dir}}, filepath.Join(dir, "base"))
	if err != nil {
		t.Fatal(err)
	}
	same(t, "profile.md", p.JSON("0a1b2c3"))
}

func TestDraw(t *testing.T) {
	run := build(t, "", [2]string{"j", stream("0 start p", "0 run p TestA</script>", "0 run p TestNone",
		"0 pass p TestNone 0", "1 pass p TestA</script> 1", "1 pass p - 2")})
	profile, err := BuildProfile([]Input{{"tests", writeAll(t, map[string]string{"a.traces": traces("10ms p.a")})}}, "")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		file  []byte
		shows []string
	}{
		"timings": {run.JSON("c"), []string{"<title>Test timings</title>", `"of":"work"`,
			`{"n":"p","v":2000,"e":2000,`, `{"n":"TestA\u003c/script\u003e","v":1000}`}},
		"profile": {profile.JSON("c"), []string{"<title>CPU profile</title>", `"of":"CPU time"`, `{"n":"p.a","v":10}`}},
	} {
		path := filepath.Join(writeAll(t, map[string]string{"f": string(c.file)}), "f")
		page, err := Draw(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range c.shows {
			if !strings.Contains(string(page), w) {
				t.Errorf("%s: the page lacks %s", name, w)
			}
		}
		// A bar without width is not drawn, a name does not end the script, and the page loads nothing.
		s := string(page)
		if strings.Contains(s, "TestNone") || strings.Count(s, "</script>") != 2 || strings.Contains(s, "src=") ||
			strings.Contains(s, "<!--") {
			t.Errorf("%s: the page is wrong:\n%.900s", name, s)
		}
	}
	for file, says := range map[string]string{
		"nonsense":                       "not a file of timings or of a profile",
		`{"version":2,"kind":"timings"}`: "not a file of timings or of a profile",
		`{"version":1,"kind":"timings"}`: "version 1 of timings",
		`{"version":2,"kind":"other"}`:   "not a file of timings or of a profile",
		`{"version":9,"kind":"profile"}`: "version 9 of profile",
	} {
		path := filepath.Join(writeAll(t, map[string]string{"f": file}), "f")
		if _, err := Draw(path); err == nil || !strings.Contains(err.Error(), says) || !strings.HasPrefix(err.Error(), path) {
			t.Errorf("%s: %v, want %q", file, err, says)
		}
	}
	if _, err := drawWithin(8, filepath.Join(writeAll(t, map[string]string{"f": string(run.JSON("c"))}), "f")); err == nil {
		t.Error("a file past the limit is drawn")
	}
}
