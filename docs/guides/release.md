# A release of a program

A program that you give to others should say which source it was built from, hold only what you have looked at, and come with the
licences of what is in it. This guide sets that up for a project that is written in Go. It needs two things of this library: a
tool and a script. Both come with the version of the library in your `go.mod`, so an update of the library updates them too.

| You want | Run |
|---|---|
| The version to stamp into the program | `scripts/version.sh`, see [below](#the-version) |
| To check a program that you built | `go tool release check PROGRAM VERSION` |
| The licences of all that is in it | `go tool release licenses PACKAGE` |

## The tool

Add it to `go.mod`:

```
go get -tool github.com/sineferro/libhootl/cmd/release
```

It is a program on Cobra, which your program has already if it uses `cli/program`. Then no module is added to yours.

## The version

Make `scripts/version.sh`, and make it executable. It runs the script of the library, which Go fetches if it is not there yet:

```sh
#!/bin/sh
# Prints the version of the source, to stamp into the program. The script is libhootl's, in the version that go.mod names.
set -eu
go=${GO:-go} module=github.com/sineferro/libhootl
"$go" mod download "$module"
exec sh "$("$go" list -m -f '{{.Dir}}' "$module")/scripts/version.sh" "$@"
```

It prints the first seven characters of the commit, after the tag if the commit has one: `v1.2.0-0a1b2c3`. If a file was changed
or added, `-dirty` follows. With `--time` it prints the time of the commit in seconds since 1970, for the dates in a package.

An archive that git makes, such as the source that GitHub offers with a release, has no repository in it. For that make the file
`scripts/archived.txt`, which git fills in:

```
commit $Format:%H$
time $Format:%ct$
tag $Format:%(describe:tags=true,match=v[0-9]*,exclude=*-*)$
```

and say so in `.gitattributes`:

```
/scripts/archived.txt export-subst
```

In a Dockerfile and in a workflow, take the version on a line of its own. If it is taken inside the arguments of another command,
the shell ignores a failure, and the program is built without a version:

```
version=$(scripts/version.sh) && go build -trimpath -ldflags "-X main.stamped=$version" -o program .
```

A container build needs the `.git` directory, or an archive, and a workflow has to fetch the tags (`fetch-depth: 0`).

## The check

List the modules that the program may link in `scripts/release-modules.txt`, one path per line. A line that begins with `#` is a
comment. A project with several programs has a list for each, and names it with `--modules`. Build the program without cgo, and
check it:

```
CGO_ENABLED=0 GOFLAGS= GOWORK=off go build -trimpath -ldflags "-X main.stamped=$version" -o program .
go tool release check program "$version"
```

The check says everything that is wrong at once:

| It says | Do this |
|---|---|
| The program links a module that the list does not have | Look at its licence, and at whether you want it. Then add the line, or stop using it |
| The list has a module that the program does not link: the line is stale | Remove the line. A module that got a new path, such as `/v2`, is both: change the line |
| The program links a module from a workspace, or one that is replaced | Build with `GOWORK=off`, and without a `replace` in `go.mod` |
| It was built with tags, or with cgo | Build as above. A tag may switch on code that is for tests |
| It does not hold the version, or prints another | Look at the name in `-X`. The linker says nothing if there is no such variable |
| The version is empty | The command that makes it failed: see [above](#the-version) |

A program for another computer cannot be run here, so the check looks for the version in its bytes, but not in what Go records
there of the build. Your program has to answer `--version` with the version alone in its first line, as one on `cli/program` does.

Run the check in a test too, on a program that the test builds. Then a change of `go.mod` that needs another list fails at once,
and not on the day of a release.

## The files

A release has the program as `NAME-linux-amd64` and `NAME-linux-arm64`, and the output of `sha256sum` for them in `SHA256SUMS`.
With these names [a workflow can run it](run-release.md).

## The licences

`go tool release licenses .` prints the licences and notices of your module, of each module that the package `.` links, and of Go.
It finds them at the root of a module, and beside the packages and the embedded files that are linked. It fails if a module has
none. Put the output beside the program.

The list of modules is not read for this, so a stale line cannot break it.

For a package of another module, give its directory: `go tool release licenses --dir ../other .`

## When you build for another computer

`go tool` builds the tool for the computer that `GOOS` and `GOARCH` name, and with the C compiler that `CC` names. If those are
set for your program, the tool does not run. So a script that sets them finds the tool first, and then calls it by its path:

```sh
release=$(env -u GOOS -u GOARCH CGO_ENABLED=0 "$go" tool -n release)
GOARCH=arm64 "$release" licenses .
```

The same helps where the script changes to another directory, or sets `GOWORK=off` while you try an unreleased library in a
workspace.
