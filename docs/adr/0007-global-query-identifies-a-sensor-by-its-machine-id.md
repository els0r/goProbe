# 7. global-query identifies a sensor by its machine ID, verified by the query runner

Date: 2026-12-23

## Status

Accepted

## Context

`global-query` scopes queries by **host ID** (ADR 0003), the key of a sensor's
entry in the querier config. That key was whatever the operator chose,
usually a hostname. Nothing tied it to the sensor behind the entry:

- An entry whose `addr` reached the wrong sensor returned that sensor's flows
  under the entry's host ID. A scope that granted the host ID granted another
  sensor's data, and no part of the result showed it.
- Entries could name one sensor several times (aliases). The runner detected
  such entries by comparing endpoint settings, counted the sensor once and
  reported it under the first configured key. The rule was subtle, the
  comparison could not see through two spellings of one address, and the
  scope still had to list every alias.
- goProbe already labels every row with its machine ID (`host_id`), and
  goquery-ui's detail queries select a sensor by that value. A config keyed by
  hostname needed a second, aliased entry under the machine ID to serve them.

Terms (**host ID**, **hostname**, **registered host**, **registry**) are
defined in [CONTEXT.md](../../CONTEXT.md).

Alternatives weighed:

1. **Keep operator-chosen keys and check the reported hostname.** Rejected:
   hostnames are not unique and are freely changed on the sensor, so a match
   proves little and a mismatch is often benign.
2. **Rewrite each row's `host_id` to the queried key.** Makes the output
   consistent and the misrouting invisible. Rejected.
3. **Authenticate sensors cryptographically (per-sensor certificates).**
   Proves who answered, but needs key distribution to every sensor. Out of
   scope here; it composes with this decision rather than replacing it.
4. **Key the registry by the machine ID and verify every result against the
   key it was queried under.** Chosen.

## Decision

**Identity.** A sensor's host ID is its machine ID, the value it reports as
`host_id`. A sensor has exactly one. The reference is the `host_id` the sensor
reports, in its result rows, in the migration output or in the verification
error; `/etc/machine-id`, `/var/lib/dbus/machine-id` and `<db path>/host.id`,
in that order, are only places to look it up on the machine.

**Registry.** The querier config is keyed by host ID. An entry may record the
sensor's hostname as `host`, a selector and a label, never an identity.
`UNKNOWN`, what a sensor reports when it has no machine ID, is refused as a
key at startup. Aliases and the endpoint comparison that supported them are
removed.

**Verification.** The query runner checks the rows of every result against
the host ID the result was queried under. Rows reporting another host ID,
several, or none drop the whole result, rows and totals, and turn its status
into an error naming both IDs, so the operator can rekey the entry. A result
without rows passes: it carries no data to misattribute. Rows are never
rewritten; a reported hostname that differs from the registered `host` is
logged as a warning and kept.

**Statuses.** The runner writes `hosts_statuses`: one entry per queried host
ID, with the registered `host`. Statuses sent by a sensor are discarded. A
queried host ID without a result is an error; a result labelled with a host ID
outside the query is discarded and logged.

**Selection.** The `string` resolver accepts hostnames through the registry: a
registered host ID wins, a hostname expands to the host IDs registered with
it, any other token passes through. The authorizer's scope narrows the list
afterwards, by host ID.

**Migration.** `global-query migrate-querier-config` queries each sensor for
one row, prints the config rekeyed by the reported `host_id` with the former
key as `host`, and leaves every entry it cannot rekey unambiguously under its
key, with the reason.

## Consequences

- Breaking: every querier config must be rekeyed, every scope must list
  machine IDs (including the value a gateway sets for the `header`
  authorizer), and alias entries must be removed. A hostname still selects
  sensors in `query_hosts`.
- A misrouted entry yields an error, never another sensor's flows under its
  host ID. A second entry for one sensor yields an error for that entry, and
  the sensor is counted once.
- Machines cloned from one image share a machine ID and cannot be told apart;
  each needs a distinct one before it can be registered.
- The host ID changes with an OS reinstall, or with a lost DB volume where
  `host.id` is in use. The runner then returns the verification error naming
  the new ID until the entry and every scope listing it are rekeyed. Replacing
  hardware under the same installation keeps it.
- The check catches misconfiguration, not a hostile sensor: a sensor can
  report any `host_id`. Whoever controls a sensor or the path to it can still
  impersonate another; alternative 3 is what addresses that.
- Queriers outside the tree must label each result with the queried host ID
  and keep the sensor's `host_id` on every row, or their results are dropped.
