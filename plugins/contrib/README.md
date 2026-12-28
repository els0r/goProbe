# goProbe-contrib

> Third-party contributions for the goProbe software suite

See [github.com/els0r/goProbe-contrib](https://github.com/els0r/goProbe-contrib) for how to contribute.

## How plugins register

This module side-effect imports `github.com/els0r/goProbe-contrib` when the `goprobe_contrib` build tag is set (`contrib_gen.go` holds the `go:generate` directive; running `go generate -tags goprobe_contrib ./...` in this directory has `gen.go` write the import into `contrib_generated.go`, which is gitignored and must never be edited by hand). A contrib plugin registers itself from its `init()` with the registry in `github.com/els0r/goProbe/v4/plugins`, under a name an operator then selects in the `global-query` configuration. Three plugin kinds exist:

| Kind       | Registration                                 | Selected by                          |
|------------|----------------------------------------------|--------------------------------------|
| querier    | `plugins.RegisterQuerier(name, initFn)`      | `querier.type` / `querier.config`    |
| resolver   | `plugins.RegisterResolver(name, initFn)`     | `hosts.resolver.type` / `.config`    |
| authorizer | `plugins.RegisterAuthorizer(name, initFn)`   | `api.authz.type` / `api.authz.config` |

Registering a name twice panics at startup. Every `initFn` takes a `context.Context` and the path of the plugin's config file (empty when none was configured) and returns the plugin instance or an error, which fails startup.

## Writing an authorizer

An **authorizer** turns a request to `global-query` into a **scope**, or rejects it. One authorizer is active per server. The contract lives in `github.com/els0r/goProbe/v4/pkg/distributed/authz`, which depends on the standard library and the host ID type only. The vocabulary is defined in [CONTEXT.md](../../CONTEXT.md), the design in [ADR 0003](../../docs/adr/0003-global-query-scopes-queries-by-host-id-before-fan-out.md).

```go
package myauthorizer

import (
	"context"

	"github.com/els0r/goProbe/v4/pkg/distributed/authz"
	"github.com/els0r/goProbe/v4/plugins"
)

const Name = "my-authorizer"

func init() {
	plugins.RegisterAuthorizer(Name, func(ctx context.Context, cfgPath string) (authz.Authorizer, error) {
		return New(cfgPath) // read the config file, set up provider clients, caches, ...
	})
}
```

### Contract

- `Authorize(ctx, req) (authz.Scope, error)` is called once per request to the query routes (`/_query`, `/_query/sse`, `/_query/validate`), before the rate limiter. It sees a read-only view of the request (headers, TLS connection state, remote address), never the body.
- Return `authz.ErrUnauthenticated` when the request carries no valid credential (answered with `401`), `authz.ErrForbidden` when the caller may not query at all (`403`). Both may be wrapped with `%w`; they are matched with `errors.Is`. Any other error, including an unreachable provider, is answered with `503`: authorization never fails open. The error you return is logged, never shown to the caller.
- A `Scope` exposes `Principal()` and `Filter(ctx, hostIDs)`. `Filter` may only narrow: returning a host ID it was not given is treated as an authorizer failure. A scope that keeps no host of a query is answered with `403`.
- Authorization is by **host ID**, the sensor's machine ID: the key of its querier config entry and the `host_id` its result rows carry. A provider that grants access by hostname maps it to the machine IDs before returning a scope. The hostname a sensor reports about itself is never an input.

## Writing a resolver

A **resolver** turns the host query of a request (`query_hosts`) into the list of sensors to query (`hosts.Resolver` in [pkg/distributed/hosts/resolver.go](../../pkg/distributed/hosts/resolver.go)). Whatever its query language, a resolver must return **host IDs**: the machine IDs the sensors report as `host_id`, which are also the keys of the querier config.

- Never return a hostname or a former config key. `global-query` takes everything a resolver returns as a host ID, so a sensor named any other way is not found and its `hosts_statuses` entry is an error, or, with an authorizer, it falls outside the scope. A resolver whose source knows sensors by hostname maps them to machine IDs itself.
- Selecting sensors by the `host` registered in the querier config is a feature of the built-in `string` resolver only. It is not applied to the result of any other resolver.
- Leave authorization to the scope: it narrows the returned list by host ID before any sensor is queried.

See [ADR 0007](../../docs/adr/0007-host-id-is-the-machine-id-verified-by-the-query-runner.md) for the identity model.

## Writing a querier

A **querier** runs a query on the sensors behind a list of host IDs (`distributed.Querier` in [pkg/distributed/querier.go](../../pkg/distributed/querier.go)). The host ID of a sensor is its machine ID, the value goProbe reports as `host_id` on every row. The query runner verifies what a querier returns, so a querier must:

- Label every result with the host ID it was queried under, in the result's `Hostname` field, whatever the sensor reports.
- Keep the `host_id` the sensor reports on every row (`Labels.HostID`). A querier whose rows do not come from a goProbe sensor sets `Labels.HostID` to the host ID it queried. The runner drops a result whose rows carry another host ID, several or none, and reports an error naming both IDs; a result without rows passes.
- Leave `hosts_statuses` to the runner: it writes one entry per queried host ID and discards the statuses a querier sends. A queried host ID without a result is reported as an error; a result labelled with a host ID outside the query is discarded.

A querier whose configuration names each sensor can also implement `distributed.QuerierRegistry`: `HostIDsFor(hostname)` lets the `string` resolver select sensors by hostname, and `HostnameOf(id)` labels the `hosts_statuses` entry of a host ID with its `host`. Neither makes the hostname an identity.

### Caching is the plugin's job

The authorizer runs on the request path of every query. `global-query` does not cache decisions or scopes; if your provider is remote or slow, cache its answers inside the plugin (and bound the cache's lifetime so revoked access takes effect).

### The principal is not a secret

`Principal()` is the opaque, non-secret identity of the caller, used for audit only. It is attached to every log line of the request from the point of authorization on and to trace spans. Never return a token, password, API key or any other credential from it; derive a stable, non-sensitive identifier instead.
