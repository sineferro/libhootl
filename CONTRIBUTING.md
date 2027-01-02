# Contributing to libhootl

Thanks for helping. The [README](README.md) has what each package is for, and a package's own comment says how it is used. You
need Go 1.27, `make` and a unix system. CI runs the tests on Linux, and only builds them for macOS and the BSDs. For a browser it
builds some of the packages.

## What belongs here

A package belongs here when a program that nobody here wrote could use it, and it does not describe a machine. What describes
hardware is in [roost](https://github.com/sineferro/roost), and what only one program needs stays in that program. Nothing here
imports another of the [sineferro](https://www.sineferro.dev) projects.

## What a change needs

A pull request is complete: it includes the tests for what it changes, and CI passes. A few things have to be kept:

- **One place.** Several projects rely on each package. A change that breaks its users says so, and why.
- **Input.** A device may hang, or answer without end or with nonsense. Every read has a limit, and an error never quotes a
  secret. A new limit gets its line in [bounds](docs/bounds.md), which a test compares with the constant.
- **Traps.** Where the obvious way does not work, say so in the [implementation notes](docs/implementation-notes.md), so that
  nobody has to find out again.
- **Time.** Code that waits takes a `clock.Clock`. Tests wait on events, never on time.
- **Errors.** An error that is told with the file, address, line or setting that it is about names no package. Any other begins
  with its package, as `clock: the time is up`.
- **What is left out.** A nil logger logs nothing, and a nil clock is the real one. `Serve` closes the listener or connection that
  it was given, and its documentation says so.
- **Real data stays out.** Captures of real machines hold names, addresses, serials and secrets. Say of a value where it is, its
  kind and its length, never the value.
- **Dependencies** are welcome where they are the usual library for the job.
- **Code of others** keeps its header and its licence.
- **Form.** Plain ASCII, lines of at most 130 columns, and the first line of every `.go` file is
  `// SPDX-License-Identifier: BSD-3-Clause`.
- **Layers.** `repository_test.go` has what each package may import of the others and of the large outside modules. A new
  package gets its line there, and a row in the README. What is for tests alone is below `testing`, or beside the package that it
  is for.

- **Programs** in `tools` share one command line: `tools/internal/tool` has the flags and the exit codes. A new one gets its line
  in `tools/repository_test.go`, and in `tools/README.md` a session that a reader can repeat.

## Checks

```
make check          # all that CI runs but make e2e: lint, other systems, tests, race
make e2e            # against a real QEMU, ipmitool and net-snmp
```

`make check` runs every test again, and says at its end what CI runs besides. Its `make test-action` needs `node`, and does
nothing on a system other than Linux. A test looks at every workflow, but for those that
`repository_test.go` leaves out with a reason. It fails if one runs something that `make check` does not, and `repository_test.go`
gives no reason for that either.

`ci.yml` runs on every pull request and on every push to `main`. Its last job, `ci`, passes only if every other did, and is
the one that branch protection requires. The name of each other begins with its group:

- `lint`: `make lint cross`
- `unit / tests`: `make test test-clock`
- `unit / race`: `make race`
- `functional / e2e, release (amd64)`: `make e2e test-action`, and the action itself
- `functional / release (arm64)`: `make test-action`, and the action itself

The jobs of `make test` and `make race` keep their events, and the job `ci` writes where their time went with
[actions/timings](docs/guides/timings.md).

`make fuzz` runs each fuzz target for a while. Run those whose code you changed.

A test is beside the code it tests. Those in a folder `e2e` use what the packages export against programs that others wrote,
and skip where there is none; under `make e2e`, as in CI, that is a failure. `LIBHOOTL_QEMU` names the directory of the
`qemu-system-*` programs, `LIBHOOTL_IPMITOOL` an `ipmitool` that is not in the `PATH`, and `LIBHOOTL_SNMP` that of the
programs of net-snmp. Some of the devices are in no
release of QEMU yet: [ci.yml](.github/workflows/ci.yml) has the build that CI uses. The tests need no firmware and no
privileges.

## Releases

Go fetches a library by its tag, and Go's module proxy keeps what it has fetched for good. So a pushed tag is the release, and
nothing can take it back.

1. Push `main`, and wait until its workflow `ci` has passed.
2. Run `make release-check VERSION=vX.Y.Z` on that commit. It pushes nothing.
3. Make the tag, and push that one tag by its name: `git push origin refs/tags/vX.Y.Z`. Never use `git push --tags`, which
   publishes every tag that you have.
4. Publish the draft of the notes that `release.yml` makes. A published release takes no more files. That of the tools has their
   archives, which `make archives` builds here, and must not be set as the latest release.

The programs in `tools` are a module of their own, with tags of their own such as `tools/v0.1.0`. In the repository, `go.work` in
`tools` builds them with the library beside them. Whoever installs one gets the library that `tools/go.mod` names. So release the
library first. Then name that version in `tools/go.mod`, run `GOWORK=off go mod tidy` there, and go on from step 1 with
`VERSION=tools/vX.Y.Z`. `go.mod` there must never have a `replace`, as `go install` of a version refuses a module with one.

Never move or delete a tag. If a release is bad, name it in a `retract` line of `go.mod`, and make the next release.

## Commits

Commit messages say what changed and why, without pointing at an outside document, ticket or planning note.
