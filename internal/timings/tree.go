// SPDX-License-Identifier: BSD-3-Clause

package timings

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/sineferro/libhootl/files/bounded"
)

// The bars for time in which no test ran.
const (
	outsideTests    = "(outside tests: start-up, TestMain)"
	outsidePackages = "(outside packages: build, set-up)"
	betweenSteps    = "(between steps)"
)

type times struct {
	Name      string    `json:"name"`
	Started   time.Time `json:"started_at"`
	Completed time.Time `json:"completed_at"`
}

func (t times) elapsed() time.Duration {
	if t.Started.IsZero() || t.Completed.IsZero() {
		return 0
	}
	return max(0, t.Completed.Sub(t.Started))
}

type job struct {
	times
	Workflow string  `json:"workflow_name"`
	Steps    []times `json:"steps"`
}

// node is one bar. Its width is its own time and that of its children.
type node struct {
	kind    string
	waiting time.Duration // of a test
	own     time.Duration
	elapsed time.Duration // of a job, a step or a package
	kids    map[string]*node
}

func (n *node) child(name, kind string) *node {
	if n.kids == nil {
		n.kids = map[string]*node{}
	}
	c := n.kids[name]
	if c == nil {
		c = &node{kind: kind}
		n.kids[name] = c
	}
	return c
}

// width is counted in whole milliseconds of each bar, so that the parts of a bar add up to it in every output.
func (n *node) width() int64 {
	all := n.own.Milliseconds()
	for _, k := range n.kids {
		all += k.width()
	}
	return all
}

type measured struct {
	job, pkg, name           string
	own, total               time.Duration
	leaf, failed, unfinished bool
}

// MaxTold is how many failed tests are told to a Sentry one by one.
const MaxTold = 20

// Failure is a test that failed or did not end, and none of whose subtests did, or a package that failed without such a test.
type Failure struct {
	Package string
	Test    string    // "" for the package
	At      time.Time // the end of the package
}

// Failed returns what failed, each once, in the order of their names.
func (r *Report) Failed() []Failure {
	all := make([]Failure, 0, len(r.failed))
	for _, f := range r.failed {
		all = append(all, f)
	}
	slices.SortFunc(all, func(a, b Failure) int { return cmp.Or(cmp.Compare(a.Package, b.Package), cmp.Compare(a.Test, b.Test)) })
	return all
}

// Report is where the time went.
type Report struct {
	// Notes are what of the input was left out or is not whole.
	Notes []string

	root     *node
	withJobs bool
	jobs     []times
	tests    []measured
	packages map[string]*Package
	failed   map[[2]string]Failure
}

// Build reads the inputs, and the file of the jobs of the run if jobs is not empty. The file holds one or more answers of
// GitHub's REST API for the jobs of a run.
func Build(inputs []Input, jobs string) (*Report, error) {
	return buildWithin(limits{bytes: maxBytes, files: maxFiles, runs: maxRuns}, inputs, jobs)
}

func buildWithin(most limits, inputs []Input, jobsFile string) (*Report, error) {
	var jobs []job
	if jobsFile != "" {
		var err error
		if jobs, err = readJobs(jobsFile); err != nil {
			return nil, err
		}
	}
	b := &builder{left: most}
	for _, in := range inputs {
		all, err := files(in.Path, ".json", ".jsonl")
		if err != nil {
			return nil, err
		}
		for _, path := range all {
			if b.left.files--; b.left.files < 0 {
				return nil, errors.New("timings: the input is past the limit of files")
			}
			shown := strings.TrimPrefix(path[len(in.Path):], "/")
			if shown == "" {
				shown = path[strings.LastIndexByte(path, '/')+1:]
			}
			if err := b.read(clean(in.Job), path, shown); err != nil {
				return nil, err
			}
		}
	}
	r := &Report{root: &node{kind: "all"}, withJobs: jobsFile != "", packages: map[string]*Package{},
		failed: map[[2]string]Failure{}}
	r.place(b, jobs)
	r.Notes = b.notes
	return r, nil
}

func readJobs(path string) ([]job, error) {
	text, err := bounded.File(path, maxJobs)
	if err != nil {
		return nil, err
	}
	var all []job
	// gh writes the pages of an answer one after the other.
	for d := json.NewDecoder(bytes.NewReader(text)); ; {
		var page struct {
			Jobs []job `json:"jobs"`
		}
		if err := d.Decode(&page); errors.Is(err, io.EOF) {
			return all, nil
		} else if err != nil {
			return nil, errors.New(path + ": not an answer of GitHub for the jobs of a run")
		}
		all = append(all, page.Jobs...)
	}
}

// slug is how a job is named where blanks and slashes are not liked, as in the name of an artifact.
func slug(name string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), "-")
}

func (r *Report) place(b *builder, jobs []job) {
	byJob := map[string][]*pkgRun{}
	var unknown []string
	for _, p := range b.packages {
		name := ""
		if r.withJobs {
			name = p.job
			if i := slices.IndexFunc(jobs, func(j job) bool { return slug(j.Name) == slug(p.job) }); i >= 0 {
				name = clean(jobs[i].Name)
			} else if !slices.Contains(unknown, name) {
				unknown = append(unknown, name)
				b.note("%s: no job of the run has this name", name)
			}
		}
		byJob[name] = append(byJob[name], p)
	}
	if !r.withJobs {
		for _, p := range byJob[""] {
			r.addPackage(r.root, p, "")
		}
		return
	}
	workflow := "workflow"
	if len(jobs) > 0 && jobs[0].Workflow != "" {
		workflow = clean(jobs[0].Workflow)
	}
	root := r.root.child(workflow, "workflow")
	for _, j := range jobs {
		name := clean(j.Name)
		packages := byJob[name]
		delete(byJob, name)
		if j.elapsed() == 0 && len(packages) == 0 {
			continue
		}
		r.jobs = append(r.jobs, times{name, j.Started, j.Completed})
		r.addJob(root.child(name, "job"), j, name, packages)
	}
	for _, name := range sortedKeys(byJob) {
		for _, p := range byJob[name] {
			r.addPackage(root.child(name, "job"), p, name)
		}
	}
}

func (r *Report) addJob(n *node, j job, name string, packages []*pkgRun) {
	n.elapsed += j.elapsed()
	inStep := make([][]*pkgRun, len(j.Steps))
	for _, p := range packages {
		best, most := -1, time.Duration(-1)
		for i, s := range j.Steps {
			if s.Started.IsZero() || s.Completed.IsZero() {
				continue
			}
			// GitHub tells these times in whole seconds.
			from, to := later(p.first, s.Started), p.last
			if end := s.Completed.Add(time.Second); end.Before(to) {
				to = end
			}
			if overlap := to.Sub(from); overlap > most {
				best, most = i, overlap
			}
		}
		if best < 0 {
			r.addPackage(n, p, name)
		} else {
			inStep[best] = append(inStep[best], p)
		}
	}
	var steps time.Duration
	for i, s := range j.Steps {
		elapsed := s.elapsed()
		steps += elapsed
		if elapsed == 0 && len(inStep[i]) == 0 {
			continue
		}
		step := n.child(clean(s.Name), "step")
		step.elapsed += elapsed
		if len(inStep[i]) == 0 {
			step.own += elapsed
			continue
		}
		var spans []span
		for _, p := range inStep[i] {
			r.addPackage(step, p, name)
			spans = append(spans, span{p.first, p.last})
		}
		if rest := elapsed - union(spans); rest > 0 {
			step.child(outsidePackages, "rest").own += rest
		}
	}
	if rest := j.elapsed() - steps; rest > 0 && len(j.Steps) > 0 {
		n.child(betweenSteps, "rest").own += rest
	}
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// union is the time that is in any of the spans.
func union(spans []span) (all time.Duration) {
	slices.SortFunc(spans, func(a, b span) int { return a.from.Compare(b.from) })
	var until time.Time
	for _, s := range spans {
		if from := later(s.from, until); s.to.After(from) {
			all += s.to.Sub(from)
			until = s.to
		}
	}
	return all
}

func (r *Report) addPackage(parent *node, p *pkgRun, jobName string) {
	total := r.packages[p.name]
	if total == nil {
		total = &Package{ImportPath: p.name, Slowest: []Slow{}}
		r.packages[p.name] = total
	}
	n := parent.child(p.name, "package")
	before := n.width()
	n.elapsed += p.elapsed
	total.ElapsedSeconds += p.elapsed.Seconds()

	names := sortedKeys(p.tests)
	above := make(map[string]string, len(names)) // the test that a subtest is of
	for _, name := range names {
		for at := strings.LastIndexByte(name, '/'); at > 0; at = strings.LastIndexByte(name[:at], '/') {
			if p.tests[name[:at]] != nil {
				above[name] = name[:at]
				break
			}
		}
	}
	// What a subtest takes of the time of its parent: nothing, if it ran after the parent's own function had returned.
	taken := map[string]time.Duration{}
	parallelBelow, subtests := map[string]bool{}, map[string]bool{}
	failedBelow := map[string]bool{}
	for _, name := range slices.Backward(names) {
		t, up := p.tests[name], above[name]
		if up == "" {
			continue
		}
		subtests[up] = true
		parallelBelow[up] = parallelBelow[up] || t.parallel || parallelBelow[name]
		failedBelow[up] = failedBelow[up] || t.failed || t.unfinished || failedBelow[name]
		switch {
		case t.parallel:
		case parallelBelow[name]:
			taken[up] += t.spans
		default:
			taken[up] += t.work
		}
	}
	at := map[string]*node{}
	told := false
	for _, name := range names {
		t, up := p.tests[name], above[name]
		parentNode, short, kind := n, name, "test"
		if up != "" {
			parentNode, short, kind = at[up], name[len(up)+1:], "subtest"
		}
		at[name] = parentNode.child(short, kind)
		at[name].waiting += t.waited
		total.WaitingSeconds += t.waited.Seconds()
		own := max(0, t.work-taken[name])
		at[name].own += own
		r.tests = append(r.tests, measured{job: jobName, pkg: p.name, name: name, own: own, total: t.work,
			leaf: !subtests[name], failed: t.failed && !failedBelow[name], unfinished: t.unfinished})
		total.Tests++
		// A test without an end has failed only if its package did: else the run was cut off.
		if p.failed && (t.failed || t.unfinished) {
			told = true
			if !failedBelow[name] {
				r.fail(p, name)
			}
		}
	}
	if p.failed && !told {
		r.fail(p, "")
	}
	if rest := p.elapsed - union(p.running); rest > 0 {
		n.child(outsideTests, "rest").own += rest
	}
	total.WorkSeconds += float64(n.width()-before) / 1000
}

// fail keeps the first run of a test that failed.
func (r *Report) fail(p *pkgRun, test string) {
	key := [2]string{p.name, test}
	if _, known := r.failed[key]; !known {
		r.failed[key] = Failure{p.name, test, p.last}
	}
}

// slowest sorts tests by their own time, the longest first.
func slowest(tests []measured) []measured {
	return slices.SortedStableFunc(slices.Values(tests), func(a, b measured) int {
		return cmp.Or(cmp.Compare(b.own, a.own), cmp.Compare(a.pkg, b.pkg), cmp.Compare(a.name, b.name),
			cmp.Compare(a.job, b.job))
	})
}
