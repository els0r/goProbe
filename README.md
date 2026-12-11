# goProbe

[![Github Release](https://img.shields.io/github/release/els0r/goProbe.svg)](https://github.com/els0r/goProbe/releases)
[![GoDoc](https://pkg.go.dev/badge/github.com/els0r/goProbe/v4.svg)](https://pkg.go.dev/github.com/els0r/goProbe/v4)
[![Build / Test Status](https://github.com/els0r/goProbe/actions/workflows/ci-push.yml/badge.svg)](https://github.com/els0r/goProbe/actions/workflows/ci-push.yml)
[![CodeQL](https://github.com/els0r/goProbe/actions/workflows/codeql.yml/badge.svg)](https://github.com/els0r/goProbe/actions/workflows/codeql.yml)

This package comprises:

* [goProbe](./cmd/goProbe/) - A high-througput, lightweight, concurrent, network packet aggregator
* [goQuery](./cmd/goQuery/) - CLI tool for high-performance querying of goDB flow data acquired by goProbe
* [gpctl](./cmd/gpctl/) - CLI tool to interact with a running goProbe instance (for status and capture configuration)
* [gpdb](./cmd/gpdb/) - CLI tool to maintain goDB data on disk (merge/import)
* [global-query](./cmd/global-query/) - API server aggregating queries across a fleet of goProbe hosts

Data backends:

* [goDB](./pkg/goDB/) - A small, high-performance, columnar database for flow data (pkg)
* [query](./pkg/query/) - Go API for running queries against goDB
* [results](./pkg/results/) - result types (JSON schema of goQuery output)

As the name suggests, all components are written in [Go](https://golang.org/).

> [!WARNING]
> **Migrating to Version 4** - There are breaking changes for:
> * the database format
> * goProbe's configuration file format
> * goProbe's API endpoints
> * the JSON results format from `goQuery`
>
> To convert your existing pre-v4 DB to a `v4.x` compatible format, please refer to the [legacy](https://github.com/els0r/goProbe/tree/v4.1.6/cmd/legacy) conversion tool (v4.1 releases only).

## Introduction

Today, targeted analyses of network traffic patterns have become increasingly difficult due to the sheer amount of traffic encountered. To enable them, traffic needs to be captured and examined and broken down to key descriptors which yield a condensed explanation of the underlying data.

The [NetFlow](http://www.ietf.org/rfc/rfc3954.txt) standard was introduced to address this reduction. It uses the concept of flows, which combine packets based on a set of shared packet attributes. NetFlow information is usually captured on one device and collected in a central database on another device. Several software probes are available, implementing NetFlow exporters and collectors.

goProbe deviates from traditional NetFlow as flow capturing and collection is run on the same device and the flow fields reduced. It was designed as a lightweight, standalone system, providing both optimized low-footprint packet capture and a storage backend tailored to the flow data in order to provide lightning-fast analysis queries.

## Quick Start

Download the packages (deb, rpm, tarballs) from the [GitHub Releases](https://github.com/els0r/goProbe/releases) page.

To start capturing, configure [goProbe](./cmd/goProbe/). To query data produced by it, run [goQuery](./cmd/goQuery/). To query across a fleet of hosts, deploy [global-query](./cmd/global-query/).

![](./img/goprobe_system_overview.png)

## goDB

The database is a columnar block-storage. The raw attribute data is captured in `.gpf` (goProbe file) files.

`goDB` is a package which can be imported by other `go` applications.

### The `.gpf` File Structure

The database has two built-in partition dimensions: interfaces and time. These were chosen with the goal to drastically reduce the amount of data that has to be loaded during querying. In practice, most analyses are narrowed down to a time frame and a particular interface.

Time partitioning is done in two steps: per day, and within the files, per five minute intervals. The location of flow data for these intervals is specified (amongst other properties) in the `.blockmeta` files.

#### `.blockmeta` file

The `.blockmeta` file can be thought of as a partition-index and a layout for how the data is stored. Next to storing the timestamps and positions of blocks of flow data, it also captures which compression algorithm was used and provides sizing information for block decompression.

The `.blockmeta` files are vitally important and - if deleted, corrupted or modified in any way - will result in failed data reading for the *day* of data.

#### Compression

`goDB` natively supports compression. The design rationale was to sacrifice CPU cycles in order to decrease I/O load. This has proven to drastically increase performance, especially on queries involving several days and a high number of stored flow records.

Supported compression algorithms are:

* [lz4](https://github.com/lz4/lz4)
* [zstd](https://github.com/facebook/zstd)
* None (not recommended)

Check [encoders.go](./pkg/goDB/encoder/encoders/encoders.go) for the enumeration of supported compression algorithms and [encoder.go](./pkg/goDB/encoder/encoder.go) for the definition of the `Encoder` interface. Compression features are available by linking against system-level libraries (`liblz4` and `libzstd`, respectively, so if `CGO` is used (default) those must be available at runtime and consequently their development libraries are required if the project is build from source).

Alternatively, native Go implementations can be used if `CGO` is unavailable or by disabling individual or all C library dependencies (in favor of their respective native implementations) by means of the following build overrides:

| Build override                     | Effect                                            |
|------------------------------------|---------------------------------------------------|
| `CGO_ENABLED=0 go build <...>`     | Use native compression (no external dependencies) |
| `go build -tags=goprobe_noliblz4`  | Use native compression for LZ4                    |
| `go build -tags=goprobe_nolibzstd` | Use native compression for ZSTD                   |

All of the above can be combined arbitrarily.

> [!WARNING]
> Depending on OS / architecture using native compression can incur a significant performance penalty (in particular for write operations). While allowing for greater portability / ease of use it is not recommended in heavy load / throughput production environments.

### Docker deployment

Both `goProbe` and the distributed query component can be deployed using Docker or Docker Compose. In addition to the provided [docker-compose.yaml](docker-compose.yaml) in the repository root, all releases are also published as Docker images on Docker Hub. For further information, please refer to the documentation of the respective components:

* [goprobe/sensor](https://hub.docker.com/repository/docker/goprobe/sensor)
* [goprobe/query](https://hub.docker.com/repository/docker/goprobe/query)
* [goprobe/frontend](https://hub.docker.com/repository/docker/goprobe/frontend) - the goquery-ui web front end

Every image is tagged with its version (`4.2.14`, `4.2.14-rc.1`) and its commit, and two channel tags follow the releases:

| Tag | Points at |
|-|-|
| `latest` | the newest release |
| `next` | the newest tag, release candidates included |

Both channels move only after the sensor, query and frontend images of a tag were all built, so the three images under one channel always come from the same version. Pin a version tag for reproducible deployments; follow `next` to test release candidates. Background: [ADR 0006](docs/adr/0006-docker-images-move-latest-and-next-channels-after-all-builds.md).

### Shell completion

`goQuery` generates its own completion scripts:

```bash
goQuery completion bash > /etc/bash_completion.d/goquery
```

Run `goQuery completion --help` for zsh, fish and PowerShell.

### Supported Operating Systems

goProbe is currently set up to run on Linux based systems only (this might change in the future). Tested versions and their system level library dependencies include (but are most likely not limited to):

* Debian >= 7.0 `[=> liblz4-1,libzstd1]`
* Fedora >= 28 `[=> lz4-libs,libzstd]`
* Ubuntu >= 14.04 `[=> liblz4-1,libzstd1]`
* Alpine >= 3.14 `[=> lz4-dev,zstd-dev]`

## Releases

A release is an annotated tag `vX.Y.Z`, or `vX.Y.Z-rc.N` for a pre-release, pushed from `main`. The tag push runs [build-packages.yml](.github/workflows/build-packages.yml), which builds the packages, generates the release notes with [git-cliff](https://git-cliff.org) and publishes the GitHub release. CI installs git-cliff itself, so a release needs no local git-cliff.

* With git-cliff installed, `scripts/release.sh` (`--rc` for a release candidate) derives the next version from the commit titles, shows the notes and pushes the tag. `scripts/release-notes.sh vX.Y.Z` previews the notes only. Flags and versioning rules: [release skill](.claude/skills/release/SKILL.md).
* Without git-cliff, choose the version and push the tag by hand:

  ```bash
  git tag -a vX.Y.Z -m vX.Y.Z
  git push origin vX.Y.Z
  ```

  The `notes` job fails, and the GitHub release is not published, if the tag name is not `vX.Y.Z` or `vX.Y.Z-rc.N`, or if its notes are empty (no Conventional Commits since the previous tag). The same tag push also runs [build-docker.yml](.github/workflows/build-docker.yml), which pushes the Docker images regardless of the notes and moves the `next` channel, and `latest` for a final release (see [Docker deployment](#docker-deployment)).

## Authors & Contributors

* Lennart Elsen
* Fabian Kohn
* Lorenz Breidenbach
* Silvan Bitterli

This software was initially developed at [Open Systems AG](https://www.open.ch/) in close collaboration with the [Distributed Computing Group](http://www.disco.ethz.ch/) at the [Swiss Federal Institute of Technology](https://www.ethz.ch/en.html).

This repository has been forked off the Open Systems repository end of 2018 and has now been detached as a standalone project (September 2020). Bug fixes and development of new features is done in this repository.

It has undergone an almost complete re-write with version 4 in 2023.

## Bug Reports & Feature Requests

Please use the [issue tracker](https://github.com/els0r/goProbe/issues) for bugs and feature requests (or any other matter).

Make sure to branch off the `main` branch with your feature branch.

## License

See the [LICENCE](./LICENCE) file for usage conditions.
