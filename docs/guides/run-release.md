# A program in a workflow of GitHub

A test often needs a program beside it: a simulator, a server. The action `actions/run-release` starts one in a step, the steps
after it use the program, and the end of the job stops it. It fetches the program of a release and checks it first.

```yaml
      - uses: sineferro/libhootl/actions/run-release@COMMIT # vX.Y.Z
        id: lamp
        with:
          repository: OWNER/lamp
          version: v1.2.0
          args: |
            serve
            --listen=127.0.0.1:0
          ready: '^listening on '
      - env:
          READY: ${{ steps.lamp.outputs.ready }}
        run: curl -f "http://${READY#listening on }/"
```

Put a release of libhootl and its commit in the place of `COMMIT # vX.Y.Z`. It needs a runner with Linux on amd64 or arm64, and
there `git` and `curl`, which GitHub's own runners have.

| Input | Holds | Without it |
|---|---|---|
| `repository` | Whose release it is, as `OWNER/NAME` | Give a `program` |
| `version` | The release, by its tag or by the whole commit that the tag is of | Give a `program` |
| `program` | A program of your own by its path, in place of that of a release | The one of the release |
| `args` | The arguments, one to a line. Blanks at the ends of a line and empty lines are left out | None |
| `ready` | A regular expression for the line of the standard output that says that the program is ready | The program is only fetched, and not run |
| `ready-within` | How many seconds that may take | 300 |
| `dir` | A directory that you made in `$RUNNER_TEMP` with files for the program, such as a token | A new one |
| `logs` | More files to show at the end, by patterns within the directory, as `run/*.log` | The standard error alone |

| Output | Holds |
|---|---|
| `program` | The path of the program |
| `dir` | The directory of the run, which the program has its files `stdout` and `stderr` in |
| `ready` | The line that said that the program is ready |

The program starts in the workspace, so a relative path in `args` begins there. The directory of the run is removed at the end
with all that is in it, also one that you gave.

## What it runs

The program of the release that `version` names, and never of another. The release has to be one as [the guide of
releases](release.md) describes it:

- The tag is `vX.Y.Z`, or `vX.Y.Z-rc.N`. A branch, a moving tag such as `v1` and a commit that is no release are refused.
- It has the programs as `NAME-linux-amd64` and `NAME-linux-arm64`, and their checksums in `SHA256SUMS`.
- `NAME --version` prints the tag and the first seven characters of its commit, as `v1.2.0-0a1b2c3`, in its first line. [The check
  of a release](release.md#the-check) asks for the same.

## When it fails, and at the end

If the program ends before it is ready, or takes too long, the step fails with the last line of its standard error, shows the
log, and leaves nothing. At the end of the job, whether that passed or not, the program gets a `SIGTERM`. What still runs 20
seconds later, of all that it started, is killed. Then the logs are shown.

## In an action of your own

An action that starts a program of your project is a composite one with this as a step. A step of shell before it makes the files,
masks what is secret and puts together the arguments, and one after it makes the outputs. Two facts of GitHub to know:

- A composite action is not told reliably by which tag it was used: `github.action_ref` is empty in `run`, and that of the nested
  action in `with`. So write the version into your `action.yml`, and have your release workflow refuse a tag that differs.
- Only an action in JavaScript has something to do at the end of a job. GitHub does that for a nested one too, also if a later
  step of your action or of the job failed.
