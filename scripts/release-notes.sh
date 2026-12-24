#!/usr/bin/env bash
# Print the release notes for a tag (vX.Y.Z or vX.Y.Z-rc.N).
#   final: commits since the previous final tag (rc tags ignored)
#   rc:    commits since the previous tag of any kind
# The tag may not exist yet: the range then ends at HEAD.
# With a previous tag, a final line links to the full diff since it.
# Exits non-zero if the notes would be empty.
set -euo pipefail

repo_url=https://github.com/els0r/goProbe

usage() {
  echo "usage: $0 vX.Y.Z[-rc.N]" >&2
  exit 2
}

[[ $# -eq 1 ]] || usage
tag=$1
[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$ ]] || usage

cd "$(git rev-parse --show-toplevel)"

end=HEAD
if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
  end=$tag
fi

# The previous tag may share the end commit: an older rc there yields empty
# notes. The tag itself never counts, nor, for an rc, its own final release.
describe_args=(--tags --abbrev=0 --match 'v[0-9]*' --exclude "$tag")
if [[ "$tag" == *-* ]]; then
  describe_args+=(--exclude "${tag%%-*}")
else
  describe_args+=(--exclude 'v*-*')
fi

# Without a previous tag, the notes cover the whole history of HEAD.
range=()
if prev=$(git describe "${describe_args[@]}" "$end" 2>/dev/null); then
  range=("$prev..$end")
fi

notes=$(git cliff --strip all --tag "$tag" ${range[@]+"${range[@]}"})
if [[ -z "${notes//[[:space:]]/}" ]]; then
  echo "No release notes for $tag (range: ${range[*]:-all of HEAD})." >&2
  exit 1
fi
printf '%s\n' "${notes#$'\n'}"
if [[ -n "$prev" ]]; then
  printf '\n**Full Changelog**: %s/compare/%s...%s\n' "$repo_url" "$prev" "$tag"
fi
