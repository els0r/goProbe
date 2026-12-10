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

new_repo base
commit "fix(capture): handle rotation (#2)"
expect_release "fix releases a patch" v1.0.1
expect_notes "patch notes render scope and PR" v1.0.1 "- **capture**: Handle rotation (#2)"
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
expect_release "final on the commit of the last rc" v1.2.0
expect_notes "final notes span the previous final" v1.2.0 "(#4)"
expect_notes "final notes include later rcs" v1.2.0 "(#5)"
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

echo
if [[ $failures -gt 0 ]]; then
  echo "$failures check(s) failed."
  exit 1
fi
echo "All checks passed."
