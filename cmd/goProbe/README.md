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

### Host ID

A sensor reports its host ID as `host_id` in result rows. It is the first valid ID in these files, looked up in this order on every query:

1. `/etc/machine-id` (Linux)
2. `/var/lib/dbus/machine-id` (Linux)
3. `<db.path>/host.id`

An ID is valid if, after trailing newlines are removed, it consists of exactly 32 lowercase hexadecimal characters and is not all zeros, the format of `machine-id(5)`. A file that cannot be read or holds an invalid ID, for example an empty file or `uninitialized`, is skipped.

If `host.id` does not exist, the first query that finds no valid machine ID creates it with a random ID. An existing `host.id` is never overwritten: if it is empty or invalid, the host ID is `UNKNOWN` until the operator writes a valid ID to it or removes it, so that the next query creates a new one.

If no file holds a valid ID and `host.id` cannot be created, the host ID is `UNKNOWN`; it is never empty. To look up the host ID of a sensor, read the `host_id` it reports; the files above may be absent or differ inside a container.

The host ID belongs to the operating system installation, not to the hardware:

| Event | Host ID |
|-|-|
| Hardware is replaced, or the system disk moves to another machine | unchanged |
| The operating system is reinstalled | new |
| A disk or VM image is cloned with its machine ID | shared by all clones |
| `host.id` is the source and `db.path` is lost | new |

Update everything that refers to a sensor by its `host_id`, such as the `global-query` querier configuration and [scopes](../global-query/README.md#authorization), when it changes.

- **Reinstallation:** to keep the host ID, restore the previous `/etc/machine-id` before goProbe serves queries.
- **Images:** give every clone its own machine ID, e.g. with `systemd-machine-id-setup` at first boot. An `/etc/machine-id` that is empty or contains `uninitialized` is skipped, so a sensor serving queries before the file holds an ID reports the ID of the next valid source, and its host ID changes once the machine ID is set. Start goProbe after the machine ID is set.
- **Containers:** mount the host's `/etc/machine-id` read-only, or keep `db.path` on a persistent volume if the image has no machine ID.

## API

If `api.addr` is set (a `host:port` or a `unix:/path` socket), goProbe spawns a command-and-control HTTP API server, to provide access to its internal state as well as a query API to query data from the goDB database to which it writes.

The API is able to bind on UNIX sockets.

### API keys

Authentication is opt-in. Without `api.authn` keys the API is open: every route answers without a credential, and the [OpenAPI spec](#documentation) declares no security.

With at least one key configured, every operation except health, ready and info needs one of the keys as `Authorization: Bearer <key>`, or the API answers `401` with `WWW-Authenticate: Bearer`. That covers the query, status and config routes, and the spec declares the `bearer` scheme for them. `Authorization: digest <key>` is accepted as well; the spec does not declare it. These routes stay open:

- `/-/health`, `/-/ready` and `/-/info`, which the spec declares with `security: []`.
- The OpenAPI documentation: `/openapi.yaml`, `/openapi.json`, `/docs` and `/schemas`.
- `/metrics` and `/debug/pprof`. Serve them on a [separate listener](#metrics-and-profiling) or restrict them at the network level.

| Key | Flag | Environment | Meaning |
|-|-|-|-|
| `api.authn.keys` | `--api.authn.keys` | `API_AUTHN_KEYS` | List of keys |
| `api.authn.keys_file` | `--api.authn.keys_file` | `API_AUTHN_KEYS_FILE` | File with one key per line; blank lines and lines starting with `#` are skipped. Its keys are added to `api.authn.keys` |

A legacy `api.keys` / `--api.keys` (or `API_KEYS`) is not enforced and logs a warning at startup: move the keys to `api.authn`.

A key must be at least 32 characters long, e.g. `openssl rand -hex 32`. A `keys_file` that is missing, unreadable or holds no key stops goProbe at startup. Keys are read at startup; restart goProbe to apply a changed key file.

With `api.profiling` enabled, goProbe refuses to start if keys are passed with the `--api.authn.keys` flag: `/debug/pprof/cmdline` serves the command line. Pass them with `--api.authn.keys_file`, `API_AUTHN_KEYS` or the configuration file.

Keep keys out of the configuration file and the environment by pointing `api.authn.keys_file` (or `API_AUTHN_KEYS_FILE`) at a file readable only by goProbe's user:

```yaml
api:
  addr: 192.0.2.10:8145
  authn:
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

The clients send the key as-is over any transport. goProbe serves plain HTTP: where the trust boundary requires it, protect the transport, e.g. with a TLS-terminating reverse proxy or ingress, and point the client at its `https://` address.

### Metrics and profiling

`api.metrics` enables Prometheus metrics at `/metrics`, `api.profiling` enables runtime profiles under `/debug/pprof`. Both are off by default. The API listener serves them unless `api.observability_addr` is set.

| Key | Flag | Environment | Meaning |
|-|-|-|-|
| `api.observability_addr` | `--api.observability_addr` | `API_OBSERVABILITY_ADDR` | Address of a separate listener for `/metrics` and `/debug/pprof`: a `host:port` or a `unix:/path` socket |

With `api.observability_addr` set, the enabled routes are served at that address only, and the API listener answers `404` for them. The observability listener serves nothing else: no query, status, config or health routes.

The observability listener has no authentication or encryption, and `api.authn` keys do not apply to it. Bind it to a loopback or management address, or to a unix socket, that only the monitoring system can reach.

It does not need the API. With `api.addr` unset, goProbe opens no API listener and serves its metrics only:

```yaml
api:
  observability_addr: localhost:6060
  metrics: true
```

goProbe refuses to start if `api.observability_addr` equals `api.addr`, or if it is set while both `api.metrics` and `api.profiling` are off.

### Documentation

The goProbe API is described by an OpenAPI 3.0.3 specification generated from the registered routes. A running goProbe serves it at `/openapi.yaml` (also `/openapi.json`) with interactive documentation at `/docs`. Only with `api.authn` keys configured does the spec declare the `bearer` security scheme and a `401` response on every operation that requires a key, and only then does `/docs` offer "Authorize". `--openapi.spec-outfile` writes the spec of the given configuration, so pass the configuration whose keys the spec should reflect. To write the spec to a file without starting the capture, run:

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
