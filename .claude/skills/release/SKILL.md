---
name: release
description: Cut a goProbe release or release candidate by pushing an annotated tag from main with scripts/release.sh, or preview release notes with scripts/release-notes.sh. Use when asked to release, tag, cut an rc, bump the version, or preview the next release's notes.
---

# Releasing goProbe

A release is an annotated tag pushed from `main`; nothing is committed. The tag push runs `.github/workflows/build-packages.yml`, which builds the packages and publishes the GitHub release with the notes from `scripts/release-notes.sh` (git-cliff, `cliff.toml`) as its body. Tags with a `-rc.N` suffix publish as pre-releases. Background: `docs/adr/0005-releases-are-tags-with-git-cliff-notes-and-manual-major-bumps.md`.

## Preconditions

- [git-cliff](https://git-cliff.org/docs/installation) installed (CI uses 2.13.1). Without it, push the tag by hand (`git tag -a vX.Y.Z -m vX.Y.Z && git push origin vX.Y.Z`): CI generates the same notes, but the version and the empty-notes check are on you (README "Releases").
- On `main`, clean working tree, `main` equal to `origin/main`. The script checks all of this and fetches tags.

## Commands

Run from the repository root.

| Goal | Command |
|---|---|
| Final release | `scripts/release.sh` |
| Release candidate (`vX.Y.Z-rc.N`, N counts up per version) | `scripts/release.sh --rc` |
| Major release (goDB format change only) | `scripts/release.sh --major` |
| Major rc | `scripts/release.sh --major --rc`; later rcs and the final need no `--major` |
| Explicit version | `scripts/release.sh --version X.Y.Z[-rc.N]` |
| Preview notes only | `scripts/release-notes.sh vX.Y.Z[-rc.N]` |

The script prints the next version and the notes, then asks for confirmation. Show both to the user and get their go-ahead before confirming: the tag push publishes a release. `echo y | scripts/release.sh` skips the prompt only once the user has approved.

## Versioning

SemVer, from the PR titles since the last final tag:
- `feat` → minor; `fix` and every other type → patch.
- Major only with `--major`, reserved for goDB format changes that need a migration. Breaking (`!`) commits without `--major` release a minor bump; the script warns and lists them, and the notes mark them **BREAKING**. Do not add `--major` for a breaking flag, API or config change.
- rc promotion: if an `-rc.N` tag exists whose X.Y.Z is newer than the last final tag, the highest such X.Y.Z is the version: `--rc` cuts its next rc and a plain run releases it as the final, both without `--major`. If the commits since the last final tag bump beyond it, the script prints a notice and keeps the rc's version; use `--version` to override. Breaking commits on a non-major rc line still print the warning and list before the prompt. `--major` with a newer non-major rc line starts a new major line. Old-style tags without the dot (`v4.2.14-rc0`) are ignored.
- `--version` skips the bump rule and the breaking warning; it still refuses existing tags and empty notes.

## Notes range

- Final notes: previous final tag to the new tag (rc tags ignored).
- rc notes: previous tag of any kind to the new tag. An rc on the commit of the previous rc has empty notes.
- Empty notes fail both the script, which then pushes no tag, and the CI `notes` job, which blocks the GitHub release; `build-docker.yml` still pushes the images for a pushed tag.
- The notes end with a `**Full Changelog**` compare link from that previous tag to the new tag; with no previous tag there is no link.

## Changing the release tooling

After changing `scripts/release*.sh` or `cliff.toml`, run `scripts/test-release.sh` (needs git-cliff). It replays the release scenarios in throwaway repos; the PR workflow runs it with shellcheck.
