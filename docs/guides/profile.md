# Where the CPU time of tests goes

The action `actions/profile` writes where the CPU time of the tests and benchmarks of a run went, lists the functions that
take most, and says which grew since the last push to `main`. It measures and judges nothing: no number fails a job. It draws
nothing. [A command](timings.md#drawing-a-page) draws a page from its file by hand.

## What a project adds

1. A target `make profile` that writes a profile for each package, as `go test` takes only one at a time, into
   `local/profile/tests/`, and those of benchmarks into `local/profile/benchmarks/`. The file is named after the package
   below the module, with `__` for each slash: `net__wire.pb.gz`. [The Makefile here](../../Makefile) has such a target.

2. A workflow of its own, `.github/workflows/profile.yml`, beside the one of the checks:

   ```yaml
   name: profile
   on:
     push:
       branches: [main]
     workflow_dispatch:
   permissions:
     contents: read
     actions: read
   jobs:
     profile:
       runs-on: ubuntu-26.04
       timeout-minutes: 60
       steps:
         - uses: actions/checkout@COMMIT # vX.Y.Z
           with:
             persist-credentials: false
         - uses: actions/setup-go@COMMIT # vX.Y.Z
           with:
             go-version-file: go.mod
         - run: make profile
         - uses: sineferro/libhootl/actions/profile@COMMIT # vX.Y.Z
           if: ${{ !cancelled() }}
   ```

Put a release and its commit in the place of `COMMIT # vX.Y.Z`. The action needs a runner with Linux, and there `bash` and
`gh`. It sets up Go itself, and never fails the job: what it cannot have, it tells as a warning, and writes the rest.

| Input | Holds | Without it |
|---|---|---|
| `tests` | The directory of the profiles of the tests | `local/profile/tests` |
| `benchmarks` | That of the benchmarks, which may be empty or not there | `local/profile/benchmarks` |
| `baseline` | A profile of tests to compare with | That of the last run of this workflow for a push to `main` that passed, if any |
| `name` | The artifact of the results | `profile` |
| `token` | The token that reads that run | That of the job |

## What comes out

The summary of the run has the 20 functions with the most CPU time of their own, and the 10 whose share of it grew most since
the baseline. Shares are compared and not seconds, as runners differ in speed. A run without a baseline is no fault, and
neither is a profile without samples, as of a package whose tests are over before the first sample. The run leaves the
artifact `profile`, or what the input `name` says:

| File | Holds |
|---|---|
| `profile.json` | The stacks with their CPU time and the comparison with the baseline, [as below](#the-form-of-profilejson) |
| `profile-tests.pb.gz` | The profiles of the tests as one, for `go tool pprof` |
| `profile-benchmarks.pb.gz` | Those of the benchmarks |
| `folded.txt` | Folded stacks in milliseconds |
| `top.txt` | What `go tool pprof -top` says of both |
| `summary.md` | The summary |

To fetch the files of a commit on `main`, with `profile.yml` the file of the workflow. The profiles are of that workflow and
not of `ci`:

```
run=$(gh run list -R OWNER/NAME --workflow profile.yml --branch main --commit SHA --status success \
  --json databaseId --jq '.[0].databaseId')
gh run download "$run" -R OWNER/NAME -n profile -D profile
```

`SHA` is the whole hash. GitHub keeps an artifact for some weeks only.

## The form of profile.json

A run of the tests of one package, compared with a baseline in which `p.old` took most, and with one file that was not read:

```json
{
  "version": 1,
  "kind": "profile",
  "commit": "0a1b2c3",
  "tree": {
    "name": "all",
    "kind": "all",
    "seconds": 0.03,
    "children": [
      {
        "name": "tests",
        "kind": "run",
        "seconds": 0.03,
        "children": [
          {"name": "bad", "kind": "package", "seconds": 0},
          {
            "name": "net/wire",
            "kind": "package",
            "seconds": 0.03,
            "children": [
              {
                "name": "testing.tRunner",
                "kind": "function",
                "seconds": 0.03,
                "children": [{"name": "p.read", "kind": "function", "seconds": 0.03}]
              }
            ]
          }
        ]
      }
    ]
  },
  "baseline": {
    "run": "tests",
    "functions": [
      {"name": "p.read", "share_percent": 100, "baseline_share_percent": 25},
      {"name": "p.old", "share_percent": 0, "baseline_share_percent": 75}
    ]
  },
  "notes": ["bad.traces: not what go tool pprof -traces prints"]
}
```

| Member | Holds |
|---|---|
| `version` | The number of the form, 1. It changes when a program that reads the file has to |
| `kind` | `profile` |
| `commit` | The commit that was profiled, or `unknown` |
| `tree` | The stacks, as bars like those of [totals.json](timings.md#the-form-of-totalsjson) |
| `baseline` | The comparison. Not there without a baseline or without samples |
| `notes` | What of the input was left out, as lines of text. Not there without one |

A bar has `name`, `kind`, `seconds` and `children`. `seconds` is CPU time, with that of the bars on it: a stack is the way
from a bar of the kind `package` to a bar with time of its own, which is its `seconds` less that of its `children`. The kinds
are `all`, then `run` (`tests` or `benchmarks`), `package` (below the module) and `function`, the outermost call first. A
package without samples has no `children`.

`baseline` has:

| Member | Holds |
|---|---|
| `run` | The run that is compared, `tests`. Benchmarks are not |
| `functions` | Each function with CPU time of its own in the run or in the baseline, what grew most first |

A function has its `name`, and the part of the CPU time of all that it took itself, in percent: `share_percent` now and
`baseline_share_percent` before.

## Without GitHub

The command reads what `go tool pprof` lists, and needs no network:

```
go tool pprof -traces -unit=ms net__wire.pb.gz > traces/net__wire.traces
go tool timings profile --out out --commit "$(git rev-parse HEAD)" tests=traces/
```

For `go tool timings`, name the tool in `go.mod` once: `go get -tool github.com/sineferro/libhootl/cmd/timings@vX.Y.Z`.
