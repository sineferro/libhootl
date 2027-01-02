# Where the time of tests goes

The action `actions/timings` writes where the time of the tests of a run of a workflow went: the workflow, its jobs, their
steps, the packages, the tests and their subtests. It also lists the slowest tests and packages, and the tests that failed.
It draws nothing. [A command](#drawing-a-page) draws a page from its file by hand.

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
as a warning, and writes the rest.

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
have no subtests: there a name is missing to say where the time goes. The run leaves the artifact `timings`, or what the
input `name` says:

| File | Holds |
|---|---|
| `totals.json` | The tree of the run and the totals of each package, [as below](#the-form-of-totalsjson) |
| `folded.txt` | Folded stacks in milliseconds, which flame graph tools such as inferno and speedscope read |
| `summary.md` | The summary |

The artifacts that the jobs upload, `timings-` and the name of the job, hold the events of `go test -json`.

To fetch the files of the run of `ci` on `main` of a commit, with `ci.yml` the file of the workflow:

```
run=$(gh run list -R OWNER/NAME --workflow ci.yml --branch main --commit SHA --status success \
  --json databaseId --jq '.[0].databaseId')
gh run download "$run" -R OWNER/NAME -n timings -D timings
```

`SHA` is the whole hash. GitHub keeps an artifact for some weeks only. To make the files of a released commit again, run the
workflow on its tag, which needs `workflow_dispatch:` under `on:`, and leave `--branch main` out above:
`gh workflow run ci.yml -R OWNER/NAME --ref vX.Y.Z`.

## The form of totals.json

A run of one job, `unit / tests`, with the test `TestA`, whose subtest waited 2 s for its turn, and with one line that was
no event:

```json
{
  "version": 2,
  "kind": "timings",
  "commit": "0a1b2c3",
  "tree": {
    "name": "all",
    "kind": "all",
    "seconds": 10,
    "children": [
      {
        "name": "ci",
        "kind": "workflow",
        "seconds": 10,
        "children": [
          {
            "name": "unit / tests",
            "kind": "job",
            "seconds": 10,
            "elapsed_seconds": 8,
            "children": [
              {"name": "(between steps)", "kind": "rest", "seconds": 1},
              {
                "name": "make test",
                "kind": "step",
                "seconds": 9,
                "elapsed_seconds": 7,
                "children": [
                  {"name": "(outside packages: build, set-up)", "kind": "rest", "seconds": 3},
                  {
                    "name": "p",
                    "kind": "package",
                    "seconds": 6,
                    "elapsed_seconds": 5,
                    "children": [
                      {"name": "(outside tests: start-up, TestMain)", "kind": "rest", "seconds": 1},
                      {
                        "name": "TestA",
                        "kind": "test",
                        "seconds": 5,
                        "children": [{"name": "one", "kind": "subtest", "seconds": 2, "waiting_seconds": 2}]
                      }
                    ]
                  }
                ]
              }
            ]
          }
        ]
      }
    ]
  },
  "packages": [
    {
      "import_path": "p",
      "work_seconds": 6,
      "elapsed_seconds": 5,
      "waiting_seconds": 2,
      "tests": 2,
      "slowest": [{"name": "TestA", "seconds": 3}, {"name": "TestA/one", "seconds": 2}]
    }
  ],
  "notes": ["1.json:1: not an event of go test -json"]
}
```

| Member | Holds |
|---|---|
| `version` | The number of the form, 2. It changes when a program that reads the file has to |
| `kind` | `timings` |
| `commit` | The commit that the tests ran on, or `unknown` |
| `tree` | The bar of all, with the other bars below it |
| `packages` | The total of each package, in the order of their paths |
| `notes` | What of the input was left out or is not whole, as lines of text. Not there without one |

A bar has:

| Member | Holds |
|---|---|
| `name` | `all`, the name of the workflow, job or step, the path of the package, or that of the test below its parent |
| `kind` | `all`, `workflow`, `job`, `step`, `package`, `test`, `subtest`, or `rest` for time in which no test ran |
| `seconds` | Its work: its own rest and the `seconds` of its `children` |
| `elapsed_seconds` | The time that passed, of a job, a step or a package. Not there if 0 or not known |
| `waiting_seconds` | How long a test or subtest stood paused by `t.Parallel`, which is no part of `seconds`. Not there if 0 |
| `children` | The bars on it, in the order of their names. Not there without one. One with 0 `seconds` may be among them |

Without the jobs of the run, the packages are right below `all`.

A member of `packages` adds up all runs of a package, as those of a job with the race detector and one without:

| Member | Holds |
|---|---|
| `import_path` | The package |
| `work_seconds` | The work of its bars |
| `elapsed_seconds` | The time that its runs took |
| `waiting_seconds` | The sum of the waiting of its tests and subtests, which may be more than the time that passed |
| `tests` | The number of tests and subtests |
| `slowest` | Up to 5 of them, by their own time: `name` is the whole name of the test, `seconds` its time without its subtests |

## Drawing a page

For a person who wants to look, `timings draw` makes of `totals.json`, or of the `profile.json` of
[CPU profiles](profile.md), one page of HTML that needs nothing else. Click to zoom, search by name, point at a bar for its
time and share:

```
go tool timings draw totals.json > flamegraph.html
```

## How to read it

- **Widths are work, not elapsed time.** A bar is the sum of the bars on it and its own rest. Tests that run beside each other
  are each counted, and so a package or a job can be wider than the time that passed. Elapsed time is told for jobs, steps
  and packages.
- A test's time is what `go test` tells: without the time that it was paused by `t.Parallel`, and to a hundredth of a second.
- Time in which no test ran has bars of its own: `(outside tests: start-up, TestMain)` in a package,
  `(outside packages: build, set-up)` in a step and `(between steps)` in a job.
- A package whose result Go took from its cache counts nothing, and is named in the notes. Run with `-count=1` to time all.
- Lines that are no events, tests without an end and output that is cut off are told in the notes, and the rest is written.

## Without GitHub

The command reads files, and needs no network:

```
go tool timings report --out out --commit "$(git rev-parse HEAD)" timings/
```

With `--jobs FILE` the tree begins at the workflow, as in the action. The file holds the answer of
`gh api --paginate repos/OWNER/NAME/actions/runs/ID/jobs`. See `go tool timings report --help`.
