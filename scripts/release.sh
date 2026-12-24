#!/usr/bin/env bash
# Cut a release: compute the next version from the Conventional Commits since
# the last final tag, preview its notes, then create and push an annotated tag.
# The tag push runs .github/workflows/build-packages.yml, which publishes the
# GitHub release with these notes.
#
#   feat -> minor, everything else -> patch, --major -> major.
#   Breaking (!) commits never bump major on their own.
#   A release candidate newer than the last final release fixes the version:
#   the final release and further rcs use its X.Y.Z (unless --major).
set -euo pipefail

usage() {
  cat >&2 <<USAGE
usage: $0 [--rc] [--major] | [--version X.Y.Z[-rc.N]]
  --rc               cut the next release candidate (vX.Y.Z-rc.N) of the next version,
                     or of the newest release candidate's version if it is newer
                     than the last final release
  --major            bump the major version (DB format changes that need a migration)
  --version VERSION  tag exactly vVERSION
USAGE
  exit "${1:-2}"
}

die() {
  echo "$*" >&2
  exit 1
}

rc=false
major=false
version=""
while [[ $# -gt 0 ]]; do
  case $1 in
    --rc) rc=true ;;
    --major) major=true ;;
    --version)
      [[ $# -ge 2 ]] || usage
      version=$2
      shift
      ;;
    -h | --help) usage 0 ;;
    *) usage ;;
  esac
  shift
done
if [[ -n "$version" ]] && { $rc || $major; }; then
  die "--version cannot be combined with --rc or --major."
fi

cd "$(git rev-parse --show-toplevel)"

check_preconditions() {
  command -v git-cliff >/dev/null 2>&1 ||
    die "git-cliff is not installed. See https://git-cliff.org/docs/installation"

  local branch
  branch=$(git rev-parse --abbrev-ref HEAD)
  [[ "$branch" == "main" ]] || die "Refusing to release from branch '$branch' (expected 'main')."
  [[ -z "$(git status --porcelain)" ]] || die "Working tree is not clean. Commit or stash first."

  git fetch --quiet --tags --force origin main
  [[ "$(git rev-parse main)" == "$(git rev-parse origin/main)" ]] ||
    die "Local main differs from origin/main. Pull or push first."
}

# Prints the breaking commits since the last final tag, one per line.
breaking_commits() {
  git cliff --unreleased --strip all \
    --body '{% for c in commits %}{% if c.breaking %}  {{ c.id | truncate(length=8, end="") }} {{ c.raw_message | split(pat="
") | first }}
{% endif %}{% endfor %}' 2>/dev/null
}

# Prints the next final version (vX.Y.Z) following the versioning rule.
next_final() {
  local last=$1 bump=auto next
  $major && bump=major
  next=$(git cliff --unreleased --bumped-version --bump "$bump" 2>/dev/null)
  [[ "$next" != "$last" ]] || die "No releasable commits since $last."

  if ! $major && [[ "$last" != "<none>" && "${next%%.*}" != "${last%%.*}" ]]; then
    {
      echo "WARNING: breaking commits since $last; releasing a minor bump (pass --major for a major release):"
      breaking_commits
    } >&2
    next=$(git cliff --unreleased --bumped-version --bump minor 2>/dev/null)
  fi
  echo "$next"
}

# Prints vX.Y.Z-rc.N with N one above the highest existing rc of vX.Y.Z.
next_rc() {
  local final=$1 n
  n=$(git tag -l "$final-rc.*" | awk -F'-rc\\.' '$2 ~ /^[0-9]+$/ && $2 + 0 > max { max = $2 + 0 } END { print max + 1 }')
  echo "$final-rc.$n"
}

# Succeeds if version $1 is greater than version $2.
version_gt() {
  [[ "$1" != "$2" && "$(printf '%s\n' "$1" "$2" | sort -V | tail -n 1)" == "$1" ]]
}

# Prints vX.Y.Z of the highest release candidate (vX.Y.Z-rc.N) if it is newer
# than the last final release $1.
pending_rc_version() {
  local last=$1 pending
  pending=$(git tag -l 'v*-rc.*' |
    awk '/^v[0-9]+\.[0-9]+\.[0-9]+-rc\.[0-9]+$/ { sub(/-rc\..*/, ""); print }' |
    sort -uV | tail -n 1)
  [[ -n "$pending" ]] || return 0
  if [[ "$last" == "<none>" ]] || version_gt "$pending" "$last"; then
    echo "$pending"
  fi
}

# Prints the version of the pending release candidate line $2, with a notice
# if the commits since the last final release $1 bump beyond it, and a warning
# listing breaking commits unless the line is a new major version.
promote_rc() {
  local last=$1 pending=$2 bumped breaking
  if [[ "${pending%%.*}" == "${last%%.*}" ]]; then
    breaking=$(breaking_commits)
    if [[ -n "$breaking" ]]; then
      {
        echo "WARNING: breaking commits since $last; continuing release candidate line $pending (pass --major for a major release):"
        printf '%s\n' "$breaking"
      } >&2
    fi
  fi
  bumped=$(next_final "$last" 2>/dev/null) || bumped=""
  if [[ -n "$bumped" ]] && version_gt "$bumped" "$pending"; then
    echo "NOTICE: commits since $last bump to $bumped; continuing release candidate line $pending (use --version to override)." >&2
  fi
  echo "$pending"
}

check_preconditions

last=$(git describe --tags --abbrev=0 --match 'v[0-9]*' --exclude 'v*-*' HEAD 2>/dev/null || echo "<none>")

if [[ -n "$version" ]]; then
  [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$ ]] ||
    die "Invalid version '$version' (expected X.Y.Z or X.Y.Z-rc.N)."
  tag="v$version"
else
  pending=$(pending_rc_version "$last")
  if [[ -n "$pending" ]] && ! $major; then
    tag=$(promote_rc "$last" "$pending")
  else
    tag=$(next_final "$last")
  fi
  if $rc; then
    tag=$(next_rc "$tag")
  fi
fi

git rev-parse -q --verify "refs/tags/$tag" >/dev/null && die "Tag $tag already exists."

echo "Last final release: $last"
echo "Next release:       $tag"
echo
notes=$(scripts/release-notes.sh "$tag")
printf '%s\n\n' "$notes"

reply=""
read -r -p "Create and push tag $tag? [y/N] " reply || true
[[ "$reply" =~ ^[Yy]$ ]] || die "Aborted."

git tag -a "$tag" -m "$tag"
git push origin "$tag" || die "Pushing $tag failed; the tag exists locally. Check whether origin has it:
  git ls-remote --tags origin $tag
Then retry the push:
  git push origin $tag
or delete the local tag before rerunning $0:
  git tag -d $tag"
echo "Pushed $tag: build-packages.yml publishes the GitHub release."
