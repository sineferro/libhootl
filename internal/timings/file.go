// SPDX-License-Identifier: BSD-3-Clause

package timings

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/sineferro/libhootl/files/bounded"
)

// The kinds of a File, and the version of the form of each. The guides say what the members hold.
const (
	kindTimings    = "timings"
	kindProfile    = "profile"
	versionTimings = 2
	versionProfile = 1
)

const maxFile = 256 << 20 // of a File that is drawn

// File is the form of totals.json and of profile.json.
type File struct {
	Version  int         `json:"version"`
	Kind     string      `json:"kind"`
	Commit   string      `json:"commit"`
	Tree     *Bar        `json:"tree"`
	Packages []Package   `json:"packages,omitempty"` // of timings
	Baseline *Comparison `json:"baseline,omitempty"` // of a profile
	Notes    []string    `json:"notes,omitempty"`
}

// Bar is a bar of the tree. Seconds is its width: work in timings, CPU time in a profile.
type Bar struct {
	Name     string  `json:"name"`
	Kind     string  `json:"kind"`
	Seconds  float64 `json:"seconds"`
	Elapsed  float64 `json:"elapsed_seconds,omitempty"`
	Waiting  float64 `json:"waiting_seconds,omitempty"`
	Children []*Bar  `json:"children,omitempty"`
}

// Comparison is how the shares of the functions in the CPU time of one run differ from those of the baseline.
type Comparison struct {
	Run       string   `json:"run"`
	Functions []Change `json:"functions"` // what grew most first
}

// Change is the share of the CPU time that a function had itself, now and in the baseline.
type Change struct {
	Name            string  `json:"name"`
	SharePercent    float64 `json:"share_percent"`
	BaselinePercent float64 `json:"baseline_share_percent"`
}

func milli(s float64) float64 { return math.Round(s*1000) / 1000 }

func barred(name string, n *node) *Bar {
	b := &Bar{Name: name, Kind: n.kind, Seconds: float64(n.width()) / 1000, Elapsed: milli(n.elapsed.Seconds()),
		Waiting: milli(n.waiting.Seconds())}
	for _, k := range sortedKeys(n.kids) {
		b.Children = append(b.Children, barred(k, n.kids[k]))
	}
	return b
}

func (f File) encoded() []byte {
	text, _ := json.Marshal(f)
	return append(text, '\n')
}

//go:embed page.html
var page string

// frame is a bar of the page: its name, width and elapsed time in milliseconds, and the bars on it.
type frame struct {
	N string   `json:"n"`
	V int64    `json:"v"`
	E int64    `json:"e,omitempty"`
	C []*frame `json:"c,omitempty"`
}

func millis(seconds float64) int64 { return int64(math.Round(seconds * 1000)) }

func framed(b *Bar) *frame {
	f := &frame{N: b.Name, V: millis(b.Seconds), E: millis(b.Elapsed)}
	for _, k := range b.Children {
		if c := framed(k); c.V > 0 {
			f.C = append(f.C, c)
		}
	}
	return f
}

// words are what the page says of its bars. About is HTML.
type words struct{ Title, About, Of string }

var drawn = map[string]struct {
	version int
	words   words
}{
	kindTimings: {versionTimings, words{
		Title: "Test timings",
		About: "Widths are <strong>work</strong>, not elapsed time: a bar is the sum of the bars below it and its own rest, " +
			"and tests that run beside each other are each counted. Elapsed time is told for jobs, steps and packages.",
		Of: "work",
	}},
	kindProfile: {versionProfile, words{
		Title: "CPU profile",
		About: "Widths are <strong>CPU time</strong>: a bar is a function with all that it called. The first bars are the " +
			"kind of run and the package whose tests ran.",
		Of: "CPU time",
	}},
}

// Draw returns a page that draws the tree of a file of timings or of a profile, and needs nothing else.
func Draw(path string) ([]byte, error) { return drawWithin(maxFile, path) }

func drawWithin(most int64, path string) ([]byte, error) {
	text, err := bounded.File(path, most)
	if err != nil {
		return nil, err
	}
	var f File
	bad := json.Unmarshal(text, &f)
	kind, known := drawn[f.Kind]
	switch {
	case bad == nil && known && f.Version != kind.version:
		return nil, fmt.Errorf("%s: version %d of %s, and version %d is drawn", path, f.Version, f.Kind, kind.version)
	case bad != nil || !known || f.Tree == nil:
		return nil, errors.New(path + ": not a file of timings or of a profile")
	}
	// Marshal escapes the signs that could end the script around it.
	data, _ := json.Marshal(struct {
		Tree  *frame   `json:"tree"`
		Notes []string `json:"notes"`
		Of    string   `json:"of"`
	}{framed(f.Tree), f.Notes, kind.words.Of})
	fill := strings.NewReplacer("<!--title-->", kind.words.Title, "<!--about-->", kind.words.About,
		"null/*data*/", string(data))
	return []byte(fill.Replace(page)), nil
}
