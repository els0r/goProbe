# 6. Docker images move `latest` and `next` channels after all builds

Date: 2026-12-11

## Status

Accepted

## Context

A `v*.*.*` tag push runs `build-docker.yml`, which builds `goprobe/sensor`,
`goprobe/query` and `goprobe/frontend` one after the other and tagged each
with the version, the commit and `latest`. Two problems followed:

- Release candidates moved `latest`, so a deployment that follows `latest`
  ran an rc.
- The frontend builds last. When its build failed, `latest` already pointed
  at the new sensor and query and still at the old frontend: a mix of
  versions that no tag describes.

Deployments want two moving targets: the newest release, and the newest tag
of any kind to test release candidates against.

Alternatives weighed:

1. **Keep `latest` on every tag, add `stable` for releases.** Rejected:
   `latest` is the tag Docker pulls by default and the name users expect to
   mean the newest release.
2. **Push channel tags from each build step, `latest` only for final tags.**
   Fixes the rc problem but keeps the mixed state after a failed build.
   Rejected.
3. **Push version and commit tags from the builds; move channels in a
   separate job that needs the builds.** `docker buildx imagetools create`
   copies a manifest list under a new tag on the registry without pulling or
   rebuilding. Chosen.

## Decision

- The build steps push `:<version>` and `:<commit sha>` only.
- A `promote` job, `needs: [build-docker]`, runs only when all three images
  of the tag were pushed. For each image it tags `:<version>` as `:next`, and
  for a final tag (no `-` in the tag name) also as `:latest`.
- `next` is the newest tag of any kind, release candidates included, so it is
  never behind `latest`. `latest` is the newest final release.
- `release-chart` keeps `needs: [build-docker]`. The chart pins the frontend
  by its version tag (ADR 0002), which exists once `build-docker` succeeds, so
  shipping the chart does not depend on the channels.

## Consequences

- A failed build moves no channel; the three images under `latest` or
  `next` always come from the same tag.
- A version tag can exist for some images and not others after a failed run.
  Re-running the failed jobs completes it and then moves the channels.
- Re-running `promote` for an older tag points the channels back at that
  tag.
- `next` and `latest` point at the same images right after a final release.
