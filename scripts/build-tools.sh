#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-3-Clause
#
# Builds what a release of tools/ has into a directory, in the place of what an earlier run left there: an archive for each
# system, with all programs, the licence, and the licences of what is in each program. Two runs of one Go at one commit give the
# same bytes. The programs are built with the library that is here, or with --released with the one that tools/go.mod names. It
# prints their version, and needs GNU tar.
# Usage: scripts/build-tools.sh [--released] DIRECTORY
set -euo pipefail
no() { echo "build-tools.sh: $*" >&2; exit 1; }
work=$(cd "$(dirname "$0")/.." && pwd)/tools/go.work
if [ "${1-}" = --released ]; then work=off; shift; fi
[ $# = 1 ] || no "usage: build-tools.sh [--released] DIRECTORY"
mkdir -p "$1"
out=$(cd "$1" && pwd)
cd "$(dirname "$0")/.."
go=${GO:-go}
time=$(scripts/version.sh --time)
staged=$(mktemp -d)
trap 'rm -rf "$staged"' EXIT
rm -f "$out"/libhootl-tools-*
# Built before the environment is that of the programs, which is not that of this one.
"$go" build -o "$staged/release" ./cmd/release
here=$("$go" env GOHOSTOS)-$("$go" env GOHOSTARCH)
# What the environment of whoever builds would change else.
export CGO_ENABLED=0 GOFLAGS='' GOWORK="$work" GOAMD64=v1 GOARM64=v8.0
programs=$("$go" -C tools list -f '{{if eq .Name "main"}}{{.ImportPath}}{{end}}' ./...)
[ -n "$programs" ] || no "tools/ has no program"
for system in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
	export GOOS=${system%-*} GOARCH=${system#*-}
	name=libhootl-tools-$system
	mkdir -p "$staged/$name/licenses"
	cp LICENSE "$staged/$name/"
	# shellcheck disable=SC2086 # one word for each program
	"$go" -C tools build -trimpath -buildvcs=true -o "$staged/$name/" $programs
	for program in $programs; do
		"$staged/release" licenses --dir tools "$program" > "$staged/$name/licenses/${program##*/}.txt"
	done
	tar -C "$staged" --sort=name --mtime="@$time" --owner=0 --group=0 --numeric-owner --mode=u=rwX,go=rX -cf - "$name" |
		gzip -9n > "$staged/$name.tar.gz"
done
# What Go wrote into them says the same of all: from one version, and changed or not.
for program in "$staged"/libhootl-tools-*-*/*; do
	[ ! -x "$program" ] || [ -d "$program" ] || "$go" version -m "$program" | awk '$1 == "mod" { print $3 } /vcs.modified=/ { print $2 }'
done | sort | uniq -c > "$staged/built"
[ "$(wc -l < "$staged/built")" = 2 ] || no "the programs were not built from one state: $(tr -s '\n ' ' ' < "$staged/built")"
# Each starts, and they are of one version.
[ -d "$staged/libhootl-tools-$here" ] || no "nothing is built for $here, so no program was tried"
for program in $programs; do "$staged/libhootl-tools-$here/${program##*/}" --version; done > "$staged/versions"
version=$(sort -u "$staged/versions")
[ "$(wc -l <<< "$version")" = 1 ] || no "the programs are not of one version: ${version//$'\n'/ }"
mv "$staged"/libhootl-tools-*.tar.gz "$out/"
echo "$version"
