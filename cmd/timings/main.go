// SPDX-License-Identifier: BSD-3-Clause

// Command timings shows where the time of the tests of a run went, from what go test -json writes. The action
// actions/timings runs it in a workflow of GitHub, and the guide docs/guides/timings.md says how a project sets it up.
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
		"Timings reads what go test -json writes, and draws a flame graph of it.", report(), record())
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
			inputs := make([]timings.Input, len(args))
			for i, arg := range args {
				job, path, named := strings.Cut(arg, "=")
				if !named || strings.Contains(job, "/") {
					job, path = filepath.Base(arg), arg
				}
				inputs[i] = timings.Input{Job: job, Path: path}
			}
			r, err := timings.Build(inputs, jobs)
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
