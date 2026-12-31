#!/bin/sh
# SPDX-License-Identifier: BSD-3-Clause
#
# Prints the version of the source whose root it runs in, for a build to stamp into a program: the first seven characters of the
# commit, after the tag if the commit has one, and with -dirty after it if a file was changed or added. An archive made by git has
# no repository, so there it reads scripts/archived.txt, which git fills in. If neither gives a version, it fails: source inside
# another repository would otherwise get the version of that one.
# Usage: version.sh [--time], which prints the time of the commit instead, in seconds since 1970.
set -eu
no() { echo "version.sh: $*" >&2; exit 1; }
case $#${1-} in 0 | 1--time) ;; *) echo "usage: version.sh [--time]" >&2; exit 2 ;; esac
[ -f go.mod ] || no "$(pwd -P) is not the root of a module"
dirty=
if [ "$(git rev-parse --show-toplevel 2>/dev/null)" = "$(pwd -P)" ]; then
	commit=$(git rev-parse --verify HEAD)
	time=$(git show -s --format=%ct HEAD)
	tags=$(git tag --points-at HEAD --list 'v[0-9]*' --sort=-version:refname)
	# The commit of a release may also have the tags of its rehearsals, such as v1.2.0-rc.1.
	tag=$(printf '%s\n' "$tags" | grep -v -e - | head -n 1)
	tag=${tag:-$(printf '%s\n' "$tags" | head -n 1)}
	status=$(git --no-optional-locks status --porcelain --untracked-files=normal)
	if [ -n "$status" ]; then dirty=-dirty; fi
else
	archived() { [ ! -f scripts/archived.txt ] || sed -n "s/^$1\$/\\1/p" scripts/archived.txt; }
	commit=$(archived 'commit \([0-9a-f]\{40\}\)')
	time=$(archived 'time \([0-9][0-9]*\)')
	# Between two tags git describes a commit as v1.2.0-3-g0123456. That is not the tag of this commit. Git describes only one
	# commit in an archive, which has to be that of a release. So the archive of a rehearsal has the commit alone.
	tag=$(archived 'tag \(v[0-9][0-9.]*\)')
	if [ -z "$commit" ]; then
		git rev-parse --show-toplevel >/dev/null || : # it says so if it refuses a repository that belongs to somebody else
		no "$(pwd -P) is neither the root of a repository nor an archive that git made, with its commit in scripts/archived.txt"
	fi
fi
if [ $# = 0 ]; then
	printf '%s\n' "${tag:+$tag-}$(printf '%s' "$commit" | cut -c1-7)$dirty"
elif [ -n "$time" ]; then
	printf '%s\n' "$time"
else
	no "scripts/archived.txt has no time of the commit"
fi
