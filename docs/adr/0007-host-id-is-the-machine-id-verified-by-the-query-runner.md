# 7. The host ID is the sensor's machine ID, registered in the querier config and verified by the query runner

Date: 2026-12-20

## Status

Accepted

## Context

`global-query` needs one identifier for a sensor that is stable, that
authorization can rely on (ADR 0003) and that a caller can feed back into the
next query. The querier config was keyed by a name the operator chose, while
result rows carry what the sensor reports: its hostname in `host` and its
machine ID in `host_id`. goquery-ui re-queries with `host_id`, so a config
keyed by a name needed the machine ID as a second key per sensor, and a scope
had to list both.

The target state is a fleet that registers itself: a sensor checks in with its
machine ID and its current hostname, and `global-query` builds its list of
sensors from that. The check-in mechanism does not exist yet. This decision
fixes the identity model so that check-in later replaces one input and nothing
else.

Terms (**host ID**, **hostname**, **scope**) are defined in
[CONTEXT.md](../../CONTEXT.md).

Alternatives weighed:

1. **Keep the operator-chosen key as the identity and write it over
   `rows[].host`.** One identifier everywhere without a schema change.
   Rejected: it makes the operator's label the identity and discards what the
   sensor reports, the opposite of the target state. A renamed config key
   changes a sensor's identity.

2. **Keep the name as key and add the machine ID as a second key (YAML
   alias).** Rejected: two identifiers per sensor in the config and in every
   scope, and sensors have to be told apart by comparing addresses and
   credentials so they are not counted twice.

3. **Learn hostnames from results.** `global-query` remembers
   `host_id -> hostname` from what it aggregates. Rejected: state in a
   stateless service, names that do not resolve after a restart, replicas that
   disagree, and no name for a sensor that fails.

4. **Poll the sensors for their identity.** Rejected for now: it is the
   check-in mechanism in the pull direction, with a new sensor endpoint, a
   refresh loop and state.

5. **Accept a mismatching machine ID with a warning for one release.**
   Rejected: it ships a release in which the scope boundary is advisory, and a
   switch that has to be removed afterwards.

## Decision

**Identity.** The host ID of a sensor is its machine ID, the value the sensor
reports as `host_id` in result rows. A sensor has exactly one. Scopes and the
querier config are keyed by it.

**Registry.** The querier config is the registry until sensors check in: one
entry per sensor, keyed by host ID, with the client settings and an optional
`host`, the sensor's hostname. The literal `UNKNOWN`, which a sensor reports when it cannot derive
an ID, is refused as a key at startup.

**Verification.** The query runner checks every sensor result before it is
aggregated. A result with a row whose `host_id` differs from the host ID the
sensor was queried under is dropped, rows and totals, and reported as an error
that names both IDs. A result without rows passes. The check lives in the
runner, not in a querier plugin, for the reason ADR 0003 gives for scopes: a
boundary does not depend on a plugin doing its part.

**Counting a sensor once.** Verification does this by identity. A sensor
listed under two keys answers under the one that is its host ID and fails under
the other. Entries are not compared by address or credential.

**Hostname.** A label and a selector, never an identity. A hostname in a
query's host list resolves to the host IDs registered with it before the scope
is applied, so it can never widen a query; a hostname outside the scope behaves
like one that does not exist. A token that matches a registered host ID is
taken as that host ID. Hostnames need not be unique.

**Results.** Rows are not rewritten: `host` is the hostname the sensor reports
at query time. `hosts_statuses` is written by `global-query` with one entry per
queried host ID, keyed by host ID for answers and failures; the map a sensor
sends is discarded. Each entry carries the registered hostname as `host` where
there is one. When the reported hostname differs from the registered one,
`global-query` logs a warning with the host ID and both names.

## Consequences

- A response names a sensor only by host IDs inside the caller's scope. A
  sensor cannot place rows under a host ID it is not registered with, nor
  report a status for another sensor.
- Breaking for every deployment whose config is keyed by a name: each sensor
  returns an error until its entry is rekeyed by machine ID. The error states
  the ID to use. Alias entries are removed. Whatever feeds the authorizer has
  to supply machine IDs. `global-query migrate-querier-config` rekeys an
  existing config by the `host_id` each sensor reports. That reported value is
  the reference; `/etc/machine-id`, `/var/lib/dbus/machine-id` and
  `<db path>/host.id`, in that order, are only places to look it up.
- Config keys are opaque. The `host` field is what keeps queries and the
  hosts panel readable.
- The registered hostname is a hand-kept copy of a sensor fact. After a rename
  the old name still selects the sensor and its rows show the new one until
  the operator updates the entry.
- A sensor listed twice costs one extra request per query until the stale
  entry is removed.
- Machines cloned with their machine ID cannot both be registered. They need
  distinct IDs first.
- The host ID follows the operating system installation, not the hardware
  ([where it comes from](../../cmd/goProbe/README.md#host-id)). A reinstalled
  sensor has a new one and returns an error until its registry entry and the
  scopes that list it are rekeyed. Restoring its `/etc/machine-id` before
  goProbe serves queries keeps the host ID. Results are not merged by hostname:
  a hostname is not unique and never an authorization input.
- Until check-in is authenticated, the registry entry is what binds a host ID
  to an address and a credential. Check-in has to provide its own binding of a
  claimed host ID to the sensor's credential.
- A registry entry has the shape of a check-in record (host ID, hostname,
  address). Check-in replaces the file as the source of entries; scopes,
  verification and the result format stay.
