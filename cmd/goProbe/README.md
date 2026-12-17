# goProbe

> High-performance network packet metadata capture and storage of flows

The tool `goProbe` is responsible for capturing packet metadata _off the wire_. Under the hood, it makes use of [slimcap](https://github.com/fako1024/slimcap) to extract the following attributes which are used to classify the packet in a flow-like data structure:

* `sip`: source IP
* `dip`: destination IP
* `dport`: destination port (if available)
* `proto`: IP protocol

Available flow counters are

* `bytes_sent`: bytes sent
* `bytes_rcvd`: bytes received
* `pkts_sent`: packets sent
* `pkts_rcvd`: packets received

Note: _a goProbe-flow is hence not a NetFlow-flow_. Nonetheless, the limited metadata collected in a goProbe-flow has helped resolved numerous network incidents and mis-configurations for almost a decade at Open Systems AG and half a decade at nect.

## Invocation

To start capturing, run

```sh
./goProbe --config goprobe.yaml
```

`-c` is the short form of `--config`.

The tool is meant to run as a service/daemon by means of init scripts or systems such as `systemctl`. Examples for such intergrations can be found inside the [examples/config](../../examples/config) folder.

### Flags and environment

Every key of the configuration file can also be passed as a flag (`--db.path`, `--api.addr`, `--autodetection.enabled`, …) or as an environment variable with dots replaced by `_` (`DB_PATH`, `API_ADDR`, `LOCAL_BUFFERS_SIZE_LIMIT`).

`goProbe version` prints the version.

## Configuration

Refer to [goprobe-example-config.yaml](../../examples/config/goprobe-example-config.yaml) for configuration options.

The `db.path` parameter is mandatory and must point to the local goDB directory (for example `/var/lib/goprobe/db`).

The configuration can be provided as YAML or as JSON.

### Live Config

The `interfaces` section of the configuration file is watched by goProbe and reloaded every 5 minutes (or on demand with `gpctl config -r`). This is in order to reflect changes to individual interfaces without having to restart capturing. This ensures that only the affected interfaces have a short downtime while capturing resumes for all other interfaces.

All other changes to the configuration _require a restart of goProbe_.

## API

If `api.addr` is set (a `host:port` or a `unix:/path` socket), goProbe spawns a command-and-control HTTP API server, to provide access to its internal state as well as a query API to query data from the goDB database to which it writes.

The API is able to bind on UNIX sockets.

### API keys

By default no key is configured and the API is open: every route answers without a credential, and goProbe logs a warning at startup.

With at least one key configured, every operation the [OpenAPI spec](#documentation) secures needs one of the keys as `Authorization: Bearer <key>`, or the API answers `401` with `WWW-Authenticate: Bearer`. That covers the query, status and config routes. `Authorization: digest <key>` is accepted as well; the spec does not declare it. These routes stay open:

- `/-/health`, `/-/ready` and `/-/info`, which the spec declares with `security: []`.
- The OpenAPI documentation: `/openapi.yaml`, `/openapi.json`, `/docs` and `/schemas`.
- `/metrics` and `/debug/pprof`. Restrict them at the network level.

| Key | Meaning |
|-|-|
| `api.keys` | List of keys |
| `api.keys_file` | File with one key per line; blank lines and lines starting with `#` are skipped. Its keys are added to `api.keys` |

A key must be at least 32 characters long, e.g. `openssl rand -hex 32`. A `keys_file` that is missing, unreadable or holds no key stops goProbe at startup. Keys are read at startup; restart goProbe to apply a changed key file.

With `api.profiling` enabled, goProbe refuses to start if keys are passed with the `--api.keys` flag: `/debug/pprof/cmdline` serves the command line. Pass them with `--api.keys_file`, `API_KEYS` or the configuration file.

Keep keys out of the configuration file and the environment by pointing `api.keys_file` (or `API_KEYS_FILE`) at a file readable only by goProbe's user:

```yaml
api:
  addr: 192.0.2.10:8145
  keys_file: /etc/goprobe/keys/api-keys
```

```
# /etc/goprobe/keys/api-keys
# global-query, site A
0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
```

The clients present a key as follows:

- `global-query`'s API client querier: `key` or `key_file` per sensor ([querier configuration](../global-query/README.md#api-client-querier-configuration)).
- [gpctl](../gpctl/): `--server.key-file`.

The clients send a key only over https, a unix socket or to a loopback address, and refuse a request that would send it in cleartext to a remote `http` address. goProbe serves plain HTTP: reach a remote sensor through a TLS-terminating reverse proxy and point the client at its `https://` address.

### Documentation

The goProbe API is described by an OpenAPI 3.0.3 specification generated from the registered routes. A running goProbe serves it at `/openapi.yaml` (also `/openapi.json`) with interactive documentation at `/docs`, which offers "Authorize" for the Bearer key. The spec declares the `bearer` security scheme whether or not keys are configured, so a spec written to a file matches every deployment. The spec lists a `401` response on every operation that requires a key. To write the spec to a file without starting the capture, run:

```sh
./goProbe --config goprobe.yaml --openapi.spec-outfile goprobe_openapi.yaml
```

The output is a single file, so no bundling step is needed. Every GitHub release also attaches it as `goprobe_<version>_openapi.yaml`.

### Using `gpctl`

The tool [gpctl](../gpctl/) was specifically designed to cover the more common control API calls to inspect `goProbe`'s internal state.

Example:

```sh
gpctl --server.addr unix:/var/run/goprobe status eth0 eth1
```

### Client

There is a [client](../../pkg/api/goprobe/client/) package available that allows to make calls to the API programmatically and retrieve data structures used by `goProbe`.

Both `gpctl` and `global-query` use it internally.
