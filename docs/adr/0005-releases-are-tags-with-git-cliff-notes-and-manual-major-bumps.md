# 5. Releases are tags with git-cliff notes, and major bumps are manual

Date: 2026-12-09

## Status

Accepted

## Context

A `v*.*.*` tag push runs `build-packages.yml` (deb/rpm/apk tarballs, OpenAPI
specs, GitHub release) and `build-docker.yml` (images, goquery-ui chart, see
ADR 0002). Picking the version and writing the notes was manual, and the notes
came from GitHub's generator.

PR titles follow Conventional Commits and `main` takes squash merges only, so
every commit on `main` carries a type, an optional scope, a `!` for breaking
changes and its PR number. That is enough to derive both the next version and
grouped notes.

The goDB on-disk format is the one change that forces users to act (a
migration). A `!` on a PR title flags any breaking change: a renamed flag, an
API field, a config key. Those do not justify a new major.

Alternatives weighed:

1. **GitHub generated release notes.** Zero tooling, but they list merged PRs
   only (commits pushed straight to `main` are missing) and cannot group by
   type. Rejected.
2. **A committed `CHANGELOG.md` updated by the release script.** Gives a
   browsable file, but a release becomes two steps: commit the changelog to
   `main`, then push the tag. The two can split: in vtrainer, the v0.45.0
   changelog commit reached `main` with no tag, so no release and no images
   were built. Rejected; the notes are written into each GitHub release's
   body, so the GitHub releases page is the changelog.
3. **Automatic major bumps on `!` commits** (git-cliff's default). Rejected:
   it would ship a major for any breaking flag or API change and dilute the
   meaning of a major for goDB users.

## Decision

- A release is an annotated tag pushed from `main`, cut by
  `scripts/release.sh`. Nothing is committed.
- `cliff.toml` holds the git-cliff configuration. Its `tag_pattern` matches
  final tags only, so the next version is computed from the last final release.
- Versioning: `feat` → minor, every other type → patch. `--major` is the only
  way to bump major and is reserved for goDB format changes that need a
  migration. If `!` commits would make git-cliff bump major and `--major` is
  not given, the script releases a minor bump and warns with the list of
  breaking commits. Notes still mark them **BREAKING**.
- Release candidates are `vX.Y.Z-rc.N`, N starting at 1 per version
  (`--rc`), published as GitHub pre-releases.
- A release candidate fixes the version of its line: if an `-rc.N` tag exists
  whose X.Y.Z is newer than the last final release, the highest such X.Y.Z is
  the next version. `--rc` cuts its next rc and a plain run promotes it to the
  final, so a major rc needs `--major` only once. If the commits since the last
  final release bump beyond it, the script prints a notice and keeps the rc's
  version; `--version` overrides. Breaking commits on a non-major rc line
  still print the breaking warning before confirmation. `--major` with a newer
  non-major rc line starts a new major line.
- `scripts/release-notes.sh <tag>` is the single notes generator, used by the
  local preview and by the `notes` job in `build-packages.yml`. Final notes
  span the previous final tag to the tag (rc tags ignored); rc notes span the
  previous tag of any kind. A final `**Full Changelog**` line links the
  GitHub compare view from that previous tag to the tag, covering the commits
  the grouped notes skip. The release job publishes them as the GitHub
  release body (`body_path`), needs the notes and every build, and fails on
  empty notes.

## Consequences

- Every GitHub release carries its artifacts and type-grouped notes, or is not
  published at all.
- `main` never receives release commits from this flow; the goquery-ui chart
  bookkeeping commit (ADR 0002) stays and is skipped in the notes.
- Notes depend on PR titles: a vague title produces a vague entry.
- A major line starts with `--major --rc` (or `--major`); its later rcs and
  its final take the rc's version without `--major`.
- A `feat` merged during a patch rc line ships in that patch release unless
  the release is cut with `--version`.
- Commits that match no type (bot bumps, merge commits) are left out of the
  notes.
