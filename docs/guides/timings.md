# Where the time of tests goes

The action `actions/timings` draws a flame graph of the tests of a run of a workflow: the workflow, its jobs, their steps,
the packages, the tests and their subtests. It also lists the slowest tests and packages, and the tests that failed.

## What a project adds

1. Each job that runs tests writes the events of `go test -json` into a directory, and uploads it as an artifact named
   `timings-` and the name of the job. In that name, a hyphen stands for blanks and other signs: the job `unit / tests`
   gives `timings-unit-tests`.

   ```yaml
   - run: set -o pipefail; go test -json ./... | go tool timings record timings/test.json
     shell: bash
   - uses: actions/upload-artifact@COMMIT # vX.Y.Z
     if: ${{ !cancelled() }}
     with:
       name: timings-unit-tests
       path: timings/
       overwrite: true # for a run that is run again
   ```

   For `go tool timings`, name the tool in `go.mod` once: `go get -tool github.com/sineferro/libhootl/cmd/timings@vX.Y.Z`.
   `timings record` prints what `go test` without `-json` would print, more or less. A job that has a way of its own to write
   `go test -json` into a file needs no tool.

2. The last job, which runs after all others, uses the action. It needs the permission to read the run:

   ```yaml
   ci:
     needs: [unit, race]
     if: ${{ !cancelled() }}
     permissions:
       contents: read
       actions: read
     steps:
       # ... what the job did before
       - uses: sineferro/libhootl/actions/timings@COMMIT # vX.Y.Z
         if: ${{ !cancelled() }}
   ```

Put a release of libhootl and its commit in the place of `COMMIT # vX.Y.Z`. The action needs a runner with Linux, and there
`bash` and `gh`, which GitHub's own runners have. It sets up Go itself. It never fails the job: what it cannot have, it tells
as a warning, and draws the rest.

| Input | Holds | Without it |
|---|---|---|
| `pattern` | Which artifacts have the test output. What stands before the first `*` is not part of the job's name | `timings-*` |
| `name` | The artifact of the results | `timings` |
| `token` | The token that reads the run | That of the job |
| `sentry-dsn` | The DSN of a Sentry, which is told of each failed test | Nothing is sent to anybody |

## Failed tests in a Sentry

A Sentry can collect the tests that fail on `main`, with one issue for each test of a package. Set a variable `SENTRY_DSN` of
the repository to the DSN of your project there (a DSN is a setting and no secret), and give it to the action of the last job:

```yaml
      - uses: sineferro/libhootl/actions/timings@COMMIT # vX.Y.Z
        if: ${{ !cancelled() }}
        with:
          sentry-dsn: ${{ github.ref == 'refs/heads/main' && vars.SENTRY_DSN || '' }}
```

So a pull request, whose red tests are work in hand, sends nothing. Give the DSN to this step alone, not to the jobs that
run tests.

An event has the name of the test, its package, the commit and the name of the repository, and nothing that the test
printed. It is told for a test that failed, or did not end in a package that failed, and none of whose subtests did. A
package that does not build, or fails with no test of it, counts as one. After 20 tests one more event says how many more
there were. All events together have 30 s, and no answer of the Sentry fails anything.

The command does the same by itself if `TIMINGS_SENTRY_DSN` is set, with `--program` and `--commit` for what it says of the
run. It never reads a plain `SENTRY_DSN`.

## What comes out

The summary of the run shows the jobs, the failed tests, the slowest packages and tests, and the tests of over 30 s that
have no subtests: there a name is missing to say where the time goes. The artifact holds:

| File | Holds |
|---|---|
| `flamegraph.html` | One page that needs nothing else. Click to zoom, search by name, point at a bar for its time and share |
| `folded.txt` | Folded stacks in milliseconds, which flame graph tools such as inferno and speedscope read |
| `totals.json` | Seconds of work and elapsed, number of tests and slowest tests of each package, by its import path |
| `summary.md` | The summary |

## How to read it

- **Widths are work, not elapsed time.** A bar is the sum of the bars on it and its own rest. Tests that run beside each other
  are each counted, and so a package or a job can be wider than the time that passed. Elapsed time is told for jobs, steps
  and packages.
- A test's time is what `go test` tells: without the time that it was paused by `t.Parallel`, and to a hundredth of a second.
- Time in which no test ran has bars of its own: `(outside tests: start-up, TestMain)` in a package,
  `(outside packages: build, set-up)` in a step and `(between steps)` in a job.
- A package whose result Go took from its cache counts nothing, and is named in the notes. Run with `-count=1` to time all.
- Lines that are no events, tests without an end and output that is cut off are told in the notes, and the rest is drawn.
- `totals.json` adds up all runs of a package, as those of a job with the race detector and one without.

## Without GitHub

The command reads files, and needs no network:

```
go tool timings report --out out timings/
```

With `--jobs FILE` the tree begins at the workflow, as in the action. The file holds the answer of
`gh api --paginate repos/OWNER/NAME/actions/runs/ID/jobs`. See `go tool timings report --help`.
