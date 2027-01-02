# Where the CPU time of tests goes

The action `actions/profile` draws a flame graph of the CPU profiles of the tests and benchmarks of a run, lists the
functions that take most, and says which grew since the last release. It measures and judges nothing: no number fails a job.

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

3. For later runs to have something to compare with, the release workflow attaches the profile of the tagged commit to the
   draft of the release. The job needs `contents: write` and `actions: read`, and the step comes after the one that makes the
   draft:

   ```yaml
   - env:
       GH_TOKEN: ${{ github.token }}
       TAG: ${{ github.ref_name }}
     run: |
       run=$(gh run list -R "$GITHUB_REPOSITORY" --workflow profile.yml --commit "$GITHUB_SHA" --status success \
         --json databaseId --jq '.[0].databaseId') || run=
       if [[ -n $run ]] && gh run download "$run" -R "$GITHUB_REPOSITORY" -n profile -D profile; then
         gh release upload "$TAG" -R "$GITHUB_REPOSITORY" profile/profile-*.pb.gz || echo '::warning::the profile is not attached'
       else
         echo '::warning::there is no CPU profile of this commit to attach'
       fi
   ```

Put a release and its commit in the place of `COMMIT # vX.Y.Z`. The action needs a runner with Linux, and there `bash` and
`gh`. It sets up Go itself, and never fails the job: what it cannot have, it tells as a warning, and draws the rest.

| Input | Holds | Without it |
|---|---|---|
| `tests` | The directory of the profiles of the tests | `local/profile/tests` |
| `benchmarks` | That of the benchmarks, which may be empty or not there | `local/profile/benchmarks` |
| `baseline` | A profile of tests to compare with | `profile-tests.pb.gz` of the latest release, if it has one |
| `name` | The artifact of the results | `profile` |
| `token` | The token that reads the release | That of the job |

## What comes out

The summary of the run has the 20 functions with the most CPU time of their own, and the 10 whose share of it grew most since
the baseline. Shares are compared and not seconds, as runners differ in speed. A run without a baseline is no fault, and
neither is a profile without samples, as of a package whose tests are over before the first sample. The artifact holds:

| File | Holds |
|---|---|
| `flamegraph.html` | One page that needs nothing else, as [that of the timings](timings.md): the kind of run, the package, then the stacks |
| `folded.txt` | Folded stacks in milliseconds |
| `profile-tests.pb.gz` | The profiles of the tests as one, for `go tool pprof` |
| `profile-benchmarks.pb.gz` | Those of the benchmarks |
| `top.txt` | What `go tool pprof -top` says of both |
| `summary.md` | The summary |

## Without GitHub

The command draws what `go tool pprof` lists, and needs no network:

```
go tool pprof -traces -unit=ms net__wire.pb.gz > traces/net__wire.traces
go tool timings profile --out out tests=traces/
```

For `go tool timings`, name the tool in `go.mod` once: `go get -tool github.com/sineferro/libhootl/cmd/timings@vX.Y.Z`.
