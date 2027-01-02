// SPDX-License-Identifier: BSD-3-Clause

// Command timings shows where the time of the tests of a run went, from what go test -json writes, and where the CPU time of
// their profiles went. The actions actions/timings and actions/profile run it in a workflow of GitHub, and the guides
// docs/guides/timings.md and docs/guides/profile.md say how a project sets them up.
package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/internal/timings"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	c := program.New("timings", "Show where the time of tests went",
		"Timings reads what go test -json writes, and draws a flame graph of it. It draws CPU profiles too.",
		report(), profile(), record())
	c.PersistentPreRunE = program.NoneEmpty
	return c
}

func report() *cobra.Command {
	var out, jobs string
	var run testRun
	c := &cobra.Command{
		Use:   "report [JOB=]PATH...",
		Short: "Write a flame graph, totals and a summary of test runs",
		Long: `Report reads the files of go test -json of each PATH, which is a file, or a directory whose files end in .json or
.jsonl. It writes folded.txt, flamegraph.html, totals.json and summary.md into the directory of --out.

With --jobs, the tree begins at the workflow, its jobs and their steps. The file holds what GitHub's REST API answers for
the jobs of a run. JOB says which of them wrote a PATH: its name, or that in small letters with a hyphen between the
words. Without JOB= it is the last part of PATH.

If TIMINGS_SENTRY_DSN is set, that Sentry is told of each test that failed and has no failed subtest, by its name and
package and nothing that it printed, 20 of them at most. Without it nothing is sent to anybody.`,
		RunE: func(c *cobra.Command, args []string) error {
			r, err := timings.Build(inputs(args), jobs)
			if err != nil {
				return exitcode.Usage.Of(err)
			}
			if err := r.Write(out); err != nil {
				return err
			}
			return tell(c.Context(), r.Failed(), run)
		},
	}
	c.Flags().StringVar(&out, "out", "", "the directory to write into")
	c.Flags().StringVar(&jobs, "jobs", "", "the file of the jobs of the run")
	c.Flags().StringVar(&run.program, "program", "tests", "the program that the failed tests are of, for Sentry")
	c.Flags().StringVar(&run.commit, "commit", "unknown", "the commit that they ran on, for Sentry")
	if err := c.MarkFlagRequired("out"); err != nil {
		panic(err)
	}
	return program.Exits(c)
}

// inputs reads the arguments [NAME=]PATH. Without NAME= it is the last part of PATH.
func inputs(args []string) []timings.Input {
	all := make([]timings.Input, len(args))
	for i, arg := range args {
		name, path, named := strings.Cut(arg, "=")
		if !named || strings.Contains(name, "/") {
			name, path = filepath.Base(arg), arg
		}
		all[i] = timings.Input{Job: name, Path: path}
	}
	return all
}

func profile() *cobra.Command {
	var out, baseline string
	c := &cobra.Command{
		Use:   "profile [NAME=]PATH...",
		Short: "Write a flame graph and a summary of CPU profiles",
		Long: `Profile reads what go tool pprof -traces -unit=ms prints for CPU profiles. Each PATH is such a file, or a
directory whose files end in .traces. A file is the profile of one package and is named after it, with __ for each slash.
NAME says what kind of run its PATHs are of, such as tests or benchmarks.

It writes folded.txt, flamegraph.html and summary.md into the directory of --out. With --baseline, the file of such an
earlier profile, the summary lists the functions of the first NAME whose share of the CPU time grew most.`,
		RunE: func(_ *cobra.Command, args []string) error {
			p, err := timings.BuildProfile(inputs(args), baseline)
			if err != nil {
				return exitcode.Usage.Of(err)
			}
			return p.Write(out)
		},
	}
	c.Flags().StringVar(&out, "out", "", "the directory to write into")
	c.Flags().StringVar(&baseline, "baseline", "", "the traces of an earlier profile, to compare with")
	if err := c.MarkFlagRequired("out"); err != nil {
		panic(err)
	}
	return program.Exits(c)
}

func record() *cobra.Command {
	c := &cobra.Command{
		Use:   "record FILE",
		Short: "Keep the events of go test -json in a file, and show them as text",
		Long: `Record copies its standard input to FILE, and prints what go test without -json would have printed, more or less:
what the packages say, and what the tests say that failed or did not end. Its exit code says nothing of the tests, so
the shell needs pipefail:

  set -o pipefail; go test -json ./... | timings record timings/test.json`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) (failed error) {
			if err := os.MkdirAll(filepath.Dir(args[0]), 0o750); err != nil {
				return err
			}
			f, err := os.Create(args[0])
			if err != nil {
				return exitcode.Usage.Of(err)
			}
			defer func() { failed = errors.Join(failed, f.Close()) }()
			return timings.Record(c.InOrStdin(), f, c.OutOrStdout())
		},
	}
	return program.Exits(c)
}
