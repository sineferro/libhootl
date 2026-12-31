#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-3-Clause
#
# Tests actions/run-release as GitHub's runner would run it, on a program and releases of its own. It needs node and go.
set -euo pipefail
[ "$(uname)" = Linux ] || { echo 'NOT RUN: the action is for Linux alone'; exit 0; }
cd "$(dirname "$0")/.."
work=$(mktemp -d)
export RUNNER_TEMP=$work/temp GITHUB_WORKSPACE=$work/workspace STATE=$work/state PIDS=$work/pids
mkdir "$RUNNER_TEMP" "$GITHUB_WORKSPACE" "$STATE" "$work/bin"
cleanup() {
	local pid
	while read -r pid; do kill -KILL "$pid" 2>/dev/null || true; done <"$PIDS"
	rm -rf "$work"
}
: >"$PIDS"
trap cleanup EXIT
${GO:-go} build -o "$work/play" ./internal/playaction

# The program: it is ready after its first line, has a child in a session of its own, and says what it was told. It has no
# --version, which only the program of a release needs.
cat >"$GITHUB_WORKSPACE/lamp" <<'END'
#!/usr/bin/env bash
[ "$1" != --version ] || { echo "no --version" >&2; exit 2; }
echo $$ >>"$PIDS"
echo "args: $*" >&2
case $1 in
refuse) echo 'no such lamp' >&2; exit 3 ;;
hang) exec sleep 600 ;;
ready-and-end) echo 'ready at once'; exit 4 ;;
esac
setsid sleep 600 &
echo $! >>"$PIDS"
[ "$1" = orphan ] || trap 'kill %1; echo "the end" >&2; exit' TERM
mkdir -p "$2/logs"
echo '::error::not a command' >"$2/logs/bulb.log"
: >"$2/logs/empty.log"
echo 'warming up'
if [ "$1" = slow ]; then printf 'ready '; sleep 0.5; fi
echo "ready $2"
while :; do sleep 0.1; done
END
chmod +x "$GITHUB_WORKSPACE/lamp"

start() { # start NAME INPUT=VALUE...: the step NAME
	# Through a pipe, as the runner reads it: a program that held the pipe would never let the step end.
	"$work/play" start "$work/$1" actions/run-release "${@:2}" 2>&1 | cat >"$work/$1.log"
}
finish() { "$work/play" end "$work/$1" >"$work/$1.end" 2>&1; }
out() { sed -n "s/^$2=//p" "$work/$1.out"; }
alive() { # how many of the processes that the program ever was still run
	local pid count=0
	while read -r pid; do if kill -0 "$pid" 2>/dev/null; then count=$((count + 1)); fi; done <"$PIDS"
	echo "$count"
}
left() { echo "$(find "$RUNNER_TEMP" -mindepth 1 -maxdepth 1 | wc -l) directories, $(alive) processes"; }
fail() {
	echo "test-run-release.sh: $*" >&2
	tail -n 20 "$work"/*.log "$work"/*.end >&2 || true
	exit 1
}
is() { [ "$2" = "$3" ] || fail "$1: '$2', and not '$3'"; }
has() { grep -qE -- "$2" "$work/$1" || fail "$1 does not have: $2"; }
refused() { # refused WORDS INPUT=VALUE...: the step fails, says why, and leaves nothing, and its end has nothing to say
	if start refused "${@:2}"; then fail "not refused: $1"; fi
	has refused.log "^::error::.*$1"
	if grep '^::warning::' "$work/refused.log"; then fail "a warning beside the refusal: $1"; fi
	is "after the refusal, $1" "$(left)" '0 directories, 0 processes'
	finish refused || fail "the end failed after the refusal: $1"
	is "the end after the refusal, $1" "$(cat "$work/refused.end")" ''
}

# Two in one job, the second with a directory that was made for it before.
mkdir "$RUNNER_TEMP/mine"
echo secret >"$RUNNER_TEMP/mine/token"
start one program=lamp ready='^ready' args="serve
	$work" || fail 'the first does not start'
start two program=lamp ready='^ready' dir="$RUNNER_TEMP/mine" logs=$'logs/*.log\nnone' \
	args=$'  serve\n\n'"$RUNNER_TEMP/mine"$'\na b' || fail 'the second does not start'
is 'both' "$(left)" '2 directories, 4 processes'
is 'the ready line' "$(out one ready)" "ready $work"
is 'the program' "$(out one program)" "$GITHUB_WORKSPACE/lamp"
is 'the directory that was given' "$(out two dir)" "$RUNNER_TEMP/mine"
is 'the arguments, one to a line' "$(cat "$(out two dir)/stderr")" "args: serve $RUNNER_TEMP/mine a b"
is 'who can read the directory' "$(stat -c %a "$(out one dir)")" 700
pid=$(cat "$(out one dir)/pid")
is 'the session, which a signal to the step does not reach' "$(ps -o sid= -p "$pid" | tr -d ' ')" "$pid"

# The end of the job: the second's leaves the first, and what is logged is no command to GitHub.
finish two || fail 'the end of the second failed'
is 'after the end of the second' "$(left)" '1 directories, 2 processes'
is 'its logs, without the empty one' "$(grep -c '^::group::' "$work/two.end")" 2
resume=$(sed -n '/What bulb logged/{n;s/^::stop-commands:://p}' "$work/two.end")
is 'what a log is between' "$(grep -A9 '^::group::What bulb logged' "$work/two.end")" "$(printf '%s\n' \
	'::group::What bulb logged' "::stop-commands::$resume" '::error::not a command' "::$resume::" '::endgroup::')"
has two.end '^the end$'
# One that was killed, whose child is left.
kill -KILL "$pid"
finish one || fail 'the end of the first failed'
has one.end '^::warning::lamp ended before the job did'
is 'after both' "$(left)" '0 directories, 0 processes'
# One that does not end by a signal: it is stopped, so SIGTERM only waits.
start stuck program=lamp ready=ready args="serve
$work" || fail 'the one to stop does not start'
kill -STOP "$(cat "$(out stuck dir)/pid")"
finish stuck || fail 'the end of one that is stuck failed'
is 'after the one that was stuck' "$(left)" '0 directories, 0 processes'
# One that writes its line in two parts.
start slow program=lamp ready='^ready' args="slow
$work" || fail 'the slow one does not start'
is 'the line that came in parts' "$(out slow ready)" "ready ready $work"
finish slow || fail 'the end of the slow one failed'
# One that ends without its child.
start orphan program=lamp ready=ready args="orphan
$work" || fail 'the one with an orphan does not start'
kill -TERM "$(cat "$(out orphan dir)/pid")"
SECONDS=0
finish orphan || fail 'the end of an orphan failed'
[ "$SECONDS" -lt 15 ] || fail 'the orphan was not told to end'
is 'after the orphan' "$(left)" '0 directories, 0 processes'

refused 'lamp ended with 3: no such lamp' program=lamp ready=ready args=refuse
refused 'lamp ended with 4: args' program=lamp ready=never args=ready-and-end
refused 'lamp was not ready within 1 s' program=lamp ready=ready args=hang ready-within=1
refused 'none ended with ENOENT' program=none ready=ready
refused 'say which line' program=lamp args=serve
refused "ready-within: 'x' is no number" program=lamp ready=ready ready-within=x
mkdir "$GITHUB_WORKSPACE/keep"
refused 'is not directly in the temporary directory' program=lamp ready=ready dir="$GITHUB_WORKSPACE/keep"
[ -d "$GITHUB_WORKSPACE/keep" ] || fail 'a directory of the workspace was removed'
mkdir "$RUNNER_TEMP/mine"
refused 'no such lamp' program=lamp ready=ready args=refuse dir="$RUNNER_TEMP/mine"

# The releases of a repository that is a file of tags and a directory for each of them. At one commit are a rehearsal and the
# release, whose tag is annotated.
cat >"$work/bin/git" <<'END'
#!/usr/bin/env bash
[ "$*" = 'ls-remote --tags https://github.com/Some/lamp' ] || { echo "git stub: $*" >&2; exit 99; }
[ ! -e "$STATE/github-down" ] || exit 128
cat "$STATE/tags"
END
cat >"$work/bin/curl" <<'END'
#!/usr/bin/env bash
set -euo pipefail
[ "$1 $2 $3 $4" = '-fsSL --retry 3 -o' ] || { echo "curl stub: $*" >&2; exit 99; }
cp "$STATE/${6#https://github.com/Some/lamp/releases/download/}" "$5"
END
chmod +x "$work/bin"/*
PATH=$work/bin:$PATH
commit=$(printf 'a%.0s' {1..40}) other=$(printf 'b%.0s' {1..40}) object=$(printf 'c%.0s' {1..40})
printf '%s\trefs/tags/%s\n' "$other" v1.2.2 "$commit" v1.2.3-rc.1 "$object" v1.2.3 "$commit" 'v1.2.3^{}' "$commit" v1 \
	>"$STATE/tags"
name=lamp-linux-$(case $(uname -m) in x86_64) echo amd64 ;; *) echo arm64 ;; esac)
release() { # release TAG STAMP: what is published at TAG says that it is STAMP
	mkdir -p "$STATE/$1"
	sed "s/echo \"no --version\" >&2; exit 2/echo $2; exit/" "$GITHUB_WORKSPACE/lamp" >"$STATE/$1/$name"
	(cd "$STATE/$1" && sha256sum "$name" >SHA256SUMS)
}
release v1.2.3 v1.2.3-aaaaaaa
release v1.2.2 v1.2.1-bbbbbbb
for ref in v1.2.3 "$commit"; do
	start release repository=Some/lamp version="$ref" ready=ready args="serve
$work" || fail "the release does not start by $ref"
	has release.log '^This is lamp v1\.2\.3-aaaaaaa$'
	is 'the program of the release' "$(out release program)" "$(out release dir)/$name"
	finish release || fail "the end of the release by $ref failed"
	is "after the release by $ref" "$(left)" '0 directories, 0 processes'
done
start fetched repository=Some/lamp version=v1.2.3 || fail 'the release is not fetched alone'
is 'one that is fetched and not run' "$("$(out fetched program)" --version), $(left)" \
	'v1.2.3-aaaaaaa, 1 directories, 0 processes'
finish fetched || fail 'the end of one that was fetched failed'
is 'the end of one that was fetched' "$(cat "$work/fetched.end")$(left)" '0 directories, 0 processes'
at() { refused "$1" repository="${3:-Some/lamp}" version="$2" ready=ready; }
at "'main' is no release of lamp" main
at "'' is no release of lamp" ''
at "'v1' is no release" v1
at "'$object' is no release" "$object"
at "'${commit:0:7}' is no release" "${commit:0:7}"
at 'v1.2.2 does not say that it is v1.2.2-bbbbbbb' v1.2.2
at 'cannot fetch SHA256SUMS of lamp v1.2.3-rc.1' v1.2.3-rc.1
at "repository: 'lamp' is not OWNER/NAME" v1.2.3 lamp
echo >>"$STATE/v1.2.3/$name"
at 'is not what the release.s SHA256SUMS says' v1.2.3
touch "$STATE/github-down"
at 'cannot read the tags' v1.2.3
echo 'test-run-release.sh: passed'
