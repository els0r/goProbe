#!/usr/bin/env bash
# Regression scenarios for scripts/release.sh and scripts/release-notes.sh.
# Each scenario repo is a throwaway clone of a local bare origin holding this
# checkout's cliff.toml and scripts; nothing is pushed anywhere else.
# Requires git and git-cliff. Exits non-zero if any check fails.
set -euo pipefail

command -v git-cliff >/dev/null 2>&1 ||
  { echo "git-cliff is not installed. See https://git-cliff.org/docs/installation" >&2; exit 1; }

src=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# Isolate from the user's git configuration (signing, hooks, default branch).
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.com
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.com

failures=0
out=""
status=0

pass() { echo "ok   $*"; }
fail() {
  echo "FAIL $*"
  printf '%s\n' "$out" | sed 's/^/     | /'
  failures=$((failures + 1))
}

# new_repo NAME: bare origin plus clone on main, tagged v1.0.0; cd into the clone.
new_repo() {
  git init -q --bare -b main "$work/$1.git"
  git init -q -b main "$work/$1"
  cd "$work/$1"
  git remote add origin "$work/$1.git"
  mkdir scripts
  cp "$src/cliff.toml" .
  cp "$src/scripts/release.sh" "$src/scripts/release-notes.sh" scripts/
  git add -A
  git commit -q -m "chore: release tooling"
  git tag -a v1.0.0 -m v1.0.0
  git push -q origin main v1.0.0
}

commit() {
  git commit -q --allow-empty -m "$1"
  git push -q origin main
}

# run CMD...: runs CMD answering "y", capturing output and exit status.
run() {
  status=0
  out=$(echo y | "$@" 2>&1) || status=$?
}

remote_tag() { [[ -n "$(git ls-remote --tags origin "refs/tags/$1")" ]]; }

# expect_release NAME TAG ARGS...: release.sh ARGS pushes TAG.
expect_release() {
  local name=$1 tag=$2
  shift 2
  run scripts/release.sh "$@"
  if [[ $status -eq 0 ]] && remote_tag "$tag"; then pass "$name"; else fail "$name: expected $tag"; fi
}

# expect_refusal NAME MESSAGE ARGS...: release.sh ARGS exits 1 with MESSAGE and pushes no tag.
expect_refusal() {
  local name=$1 message=$2 before after
  shift 2
  before=$(git ls-remote --tags origin)
  run scripts/release.sh "$@"
  after=$(git ls-remote --tags origin)
  if [[ $status -eq 1 && "$out" == *"$message"* && "$before" == "$after" ]]; then
    pass "$name"
  else
    fail "$name: expected exit 1 with '$message' and no new tag"
  fi
}

# expect_notes NAME TAG WANT [UNWANTED]: release-notes.sh TAG lists WANT and not UNWANTED.
expect_notes() {
  local name=$1 tag=$2 want=$3 unwanted=${4:-} expected
  run scripts/release-notes.sh "$tag"
  if [[ $status -eq 0 && "$out" == *"$want"* && (-z "$unwanted" || "$out" != *"$unwanted"*) ]]; then
    pass "$name"
    return
  fi
  expected="expected '$want'"
  [[ -z "$unwanted" ]] || expected+=" without '$unwanted'"
  fail "$name: $expected"
}

# expect_before NAME FIRST SECOND: the last run printed FIRST, and SECOND after it.
expect_before() {
  local name=$1 first=$2 second=$3 rest
  rest=${out#*"$first"}
  if [[ "$rest" != "$out" && "$rest" == *"$second"* ]]; then
    pass "$name"
  else
    fail "$name: expected '$first' before '$second'"
  fi
}

# expect_absent NAME TEXT: the last run did not print TEXT.
expect_absent() {
  if [[ "$out" != *"$2"* ]]; then pass "$1"; else fail "$1: unexpected '$2'"; fi
}

new_repo base
expect_notes "first release has no compare link" v1.0.0 "Release tooling" "Full Changelog"
commit "fix(capture): handle rotation (#2)"
expect_release "fix releases a patch" v1.0.1
expect_notes "patch notes render scope and PR" v1.0.1 "- **capture**: Handle rotation (#2)"
expect_notes "notes end with the compare link" v1.0.1 $'(#2)\n\n**Full Changelog**: https://github.com/els0r/goProbe/compare/v1.0.0...v1.0.1'
commit "feat(query): add filter (#3)"
expect_release "feat releases a minor" v1.1.0
expect_refusal "nothing to release" "No releasable commits since v1.1.0."

commit "feat(query): add sort (#4)"
expect_release "first rc" v1.2.0-rc.1 --rc
expect_notes "first rc notes" v1.2.0-rc.1 "(#4)"
expect_refusal "rc on the commit of the previous rc" "No release notes for v1.2.0-rc.2" --rc
commit "fix(query): sort order (#5)"
expect_release "second rc" v1.2.0-rc.2 --rc
expect_notes "second rc notes span the previous rc" v1.2.0-rc.2 "(#5)" "(#4)"
expect_notes "rc compare link starts at the previous rc" v1.2.0-rc.2 "https://github.com/els0r/goProbe/compare/v1.2.0-rc.1...v1.2.0-rc.2"
expect_release "final on the commit of the last rc" v1.2.0
expect_notes "final notes span the previous final" v1.2.0 "(#4)"
expect_notes "final notes include later rcs" v1.2.0 "(#5)"
expect_notes "final compare link starts at the previous final" v1.2.0 "https://github.com/els0r/goProbe/compare/v1.1.0...v1.2.0"
expect_notes "rc notes ignore the final on the same commit" v1.2.0-rc.2 "(#5)" "(#4)"

expect_refusal "existing tag" "Tag v1.2.0 already exists." --version 1.2.0
expect_refusal "invalid version" "Invalid version '1.2'" --version 1.2
commit "fix: typo (#6)"
run sh -c 'echo n | scripts/release.sh'
if [[ $status -eq 1 && "$out" == *"Aborted."* ]] && ! remote_tag v1.2.1; then pass "declined"; else fail "declined"; fi
touch dirty
expect_refusal "dirty tree" "Working tree is not clean."
rm dirty
git checkout -q -b feature
expect_refusal "other branch" "Refusing to release from branch 'feature'"
git checkout -q main
git commit -q --allow-empty -m "fix: unpushed (#7)"
expect_refusal "unpushed commit" "Local main differs from origin/main."

new_repo breaking
commit "feat(goDB)!: new block format (#2)"
expect_release "breaking without --major releases a minor" v1.1.0
expect_before "breaking warning lists the commit" "WARNING: breaking commits since v1.0.0" "feat(goDB)!: new block format (#2)"
expect_notes "breaking notes are marked" v1.1.0 "- **BREAKING** **goDB**: New block format (#2)"
commit "feat(goDB)!: compact index (#3)"
expect_release "breaking with --major releases a major" v2.0.0 --major
expect_absent "no breaking warning with --major" "WARNING"

new_repo promote
commit "fix(capture): handle rotation (#2)"
expect_release "patch rc" v1.0.1-rc.1 --rc
commit "feat(goDB)!: new block format (#3)"
expect_release "rc after a breaking commit keeps the rc line" v1.0.1-rc.2 --rc
expect_before "rc warns about breaking commits before tagging" "WARNING: breaking commits since v1.0.0" "Next release:"
expect_before "rc warning lists the commit" "WARNING" "feat(goDB)!: new block format (#3)"
commit "feat(query): add filter (#4)"
expect_release "final keeps the rc line" v1.0.1
expect_before "final warns about breaking commits before tagging" "WARNING: breaking commits since v1.0.0" "Next release:"
expect_before "final notices the higher bump" "NOTICE: commits since v1.0.0 bump to v1.1.0" "Next release:"

new_repo major-rc
commit "feat(goDB)!: new block format (#2)"
expect_release "major rc" v2.0.0-rc.1 --major --rc
commit "fix(goDB): migration (#3)"
expect_release "major rc line continues without --major" v2.0.0-rc.2 --rc
expect_absent "no breaking warning on a major rc line" "WARNING"
expect_release "major final" v2.0.0
expect_absent "no breaking warning on a major final" "WARNING"
expect_notes "major notes span the previous final" v2.0.0 "(#2)"

new_repo push-failure
commit "fix(capture): handle rotation (#2)"
printf '#!/bin/sh\ngrep -q " refs/tags/" && exit 1\nexit 0\n' >"$work/push-failure.git/hooks/pre-receive"
chmod +x "$work/push-failure.git/hooks/pre-receive"
expect_refusal "rejected tag push names the retry" "git push origin v1.0.1"
expect_before "rejected tag push names the check and the delete" "git ls-remote --tags origin v1.0.1" "git tag -d v1.0.1"
if git rev-parse -q --verify refs/tags/v1.0.1 >/dev/null; then pass "rejected tag push keeps the local tag"; else fail "rejected tag push keeps the local tag"; fi

echo
if [[ $failures -gt 0 ]]; then
  echo "$failures check(s) failed."
  exit 1
fi
echo "All checks passed."
