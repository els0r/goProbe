// Sensor names for the hosts panels. hosts_statuses is keyed by host ID (the
// sensor's machine ID); the panels show a name next to it:
//   1. the hostname the sensor's own rows report (labels.host),
//   2. else the host registered for the ID in global-query's querier config
//      (hosts_statuses[id].host), which also names sensors without rows,
//   3. else nothing, and the panel shows the ID itself.
// The name is a label only: detail queries keep selecting by host_id.
import type { FlowRecord } from '../flows'
import type { HostsStatuses } from '../api/domain'

export function hostNamesById(
  rows: readonly FlowRecord[],
  statuses: HostsStatuses | undefined,
): Map<string, string> {
  const names = new Map<string, string>()
  for (const [id, st] of Object.entries(statuses ?? {})) {
    if (st?.host) names.set(id, st.host)
  }
  // rows win over the registry: they carry what the sensor itself reports
  for (const r of rows) {
    if (r.host_id && r.host) names.set(r.host_id, r.host)
  }
  return names
}
