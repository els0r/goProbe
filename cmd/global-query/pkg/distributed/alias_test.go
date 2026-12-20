package distributed

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/els0r/goProbe/v4/pkg/types"
	"github.com/els0r/goProbe/v4/plugins/querier/apiclient"
	"github.com/els0r/goProbe/v4/plugins/resolver/stringresolver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// the host IDs of the aliased querier config. The aliases sort before the names, so that a
// sensor reported under its name is not a result of sorting
const (
	nameA, aliasA = "sensor-a", "0a-id"
	nameB, aliasB = "sensor-b", "0b-id"
)

// stubSensor answers every query on the plain and the SSE route with the same single flow
type stubSensor struct {
	addr    string
	queries atomic.Int64
}

func startStubSensor(t *testing.T, hostname, hostID string, bytes uint64) *stubSensor {
	t.Helper()

	res := makeResult(hostname, "eth0", bytes, 1)
	res.HostsStatuses[hostname] = results.Status{Code: types.StatusOK}
	res.Rows[0].Labels.HostID = hostID
	res.Summary.Totals = res.Rows[0].Counters
	body, err := json.Marshal(res)
	require.NoError(t, err)

	sensor := &stubSensor{}
	mux := http.NewServeMux()
	mux.HandleFunc(api.QueryRoute, func(w http.ResponseWriter, _ *http.Request) {
		sensor.queries.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	mux.HandleFunc(api.SSEQueryRoute, func(w http.ResponseWriter, _ *http.Request) {
		sensor.queries.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", api.StreamEventFinalResult, body)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	sensor.addr = srv.Listener.Addr().String()
	return sensor
}

// unusedAddr returns a local address that refuses connections
func unusedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, l.Close())
	return l.Addr().String()
}

// newAliasedRunner returns a runner on an API client querier that knows two sensors under a
// name and an alias each
func newAliasedRunner(t *testing.T, addrA, addrB string, opts ...QueryOption) *QueryRunner {
	t.Helper()

	path := filepath.Join(t.TempDir(), "querier.yaml")
	require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, `
%s: &sensor-a
  addr: %s
  timeout: 10s
%s: *sensor-a

%s: &sensor-b
  addr: %s
  timeout: 10s
%s: *sensor-b
`, nameA, addrA, aliasA, nameB, addrB, aliasB), 0o600))
	querier, err := apiclient.New(path)
	require.NoError(t, err)

	rm := hosts.NewResolverMap()
	rm.Set(stringresolver.Type, stringresolver.NewResolver(true))
	return NewQueryRunner(rm, querier, opts...)
}

func TestAliasedSensors_CountedOnce(t *testing.T) {
	const bytesA, bytesB = 10, 200

	tests := []struct {
		name       string
		queryHosts string
		bytes      uint64
		hosts      []string
	}{
		{name: "any", queryHosts: types.AnySelector, bytes: bytesA + bytesB, hosts: []string{nameA, nameB}},
		{name: "name", queryHosts: nameA, bytes: bytesA, hosts: []string{nameA}},
		{name: "alias", queryHosts: aliasA, bytes: bytesA, hosts: []string{nameA}},
		{name: "name and alias", queryHosts: nameA + "," + aliasA, bytes: bytesA, hosts: []string{nameA}},
		{name: "two aliases", queryHosts: aliasA + "," + aliasB, bytes: bytesA + bytesB, hosts: []string{nameA, nameB}},
		{name: "two names", queryHosts: nameA + "," + nameB, bytes: bytesA + bytesB, hosts: []string{nameA, nameB}},
	}
	for _, tt := range tests {
		for _, mode := range runModes {
			t.Run(tt.name+"/"+mode.name, func(t *testing.T) {
				sensorA := startStubSensor(t, nameA, aliasA, bytesA)
				sensorB := startStubSensor(t, nameB, aliasB, bytesB)
				qr := newAliasedRunner(t, sensorA.addr, sensorB.addr)

				args := baseArgs()
				args.QueryHosts = tt.queryHosts
				if mode.name == "streaming" {
					args.KeepAlive = time.Second // queries the sensors via SSE, too
				}

				res, err := mode.run(qr, t.Context(), args)
				require.NoError(t, err)

				assert.Equal(t, tt.bytes, res.Summary.Totals.BytesRcvd, "total bytes")
				assert.Equal(t, uint64(len(tt.hosts)), res.Summary.Totals.PacketsRcvd, "total packets")
				assert.Equal(t, len(tt.hosts), res.Summary.Hits.Total, "hits")
				assert.Equal(t, int64(len(tt.hosts)), sensorA.queries.Load()+sensorB.queries.Load(), "queries sent")

				var rowHosts []string
				var rowBytes uint64
				for _, row := range res.Rows {
					rowHosts = append(rowHosts, row.Labels.Hostname)
					rowBytes += row.Counters.BytesRcvd
				}
				assert.ElementsMatch(t, tt.hosts, rowHosts, "hosts in rows")
				assert.Equal(t, tt.bytes, rowBytes, "bytes in rows")
			})
		}
	}
}

func TestAliasedSensors_UnreachableReportedOnceUnderRequestedHostID(t *testing.T) {
	tests := []struct {
		name       string
		queryHosts string
		statuses   map[string]types.Status
	}{
		{
			name:       "any",
			queryHosts: types.AnySelector,
			statuses:   map[string]types.Status{nameA: types.StatusError, nameB: types.StatusOK},
		},
		{
			name:       "name and alias",
			queryHosts: nameA + "," + aliasA,
			statuses:   map[string]types.Status{nameA: types.StatusError},
		},
		{
			name:       "alias",
			queryHosts: aliasA,
			statuses:   map[string]types.Status{aliasA: types.StatusError},
		},
	}
	for _, tt := range tests {
		for _, mode := range runModes {
			t.Run(tt.name+"/"+mode.name, func(t *testing.T) {
				qr := newAliasedRunner(t, unusedAddr(t), startStubSensor(t, nameB, aliasB, 1).addr)

				args := baseArgs()
				args.QueryHosts = tt.queryHosts
				args.KeepAlive = time.Second // the SSE client does not retry a refused connection

				res, err := mode.run(qr, t.Context(), args)
				require.NoError(t, err)

				statuses := make(map[string]types.Status, len(res.HostsStatuses))
				for host, status := range res.HostsStatuses {
					statuses[host] = status.Code
				}
				assert.Equal(t, tt.statuses, statuses)
			})
		}
	}
}

// TestAliasedSensors_ScopeMatchesHostIDs pins that a scope keeps or drops host IDs, not
// sensors: a sensor is reached through exactly the host IDs the scope lists, and counted once
func TestAliasedSensors_ScopeMatchesHostIDs(t *testing.T) {
	tests := []struct {
		name       string
		allowed    []hosts.ID
		queryHosts string
		forbidden  bool
	}{
		{name: "any, name in scope", allowed: []hosts.ID{nameA}, queryHosts: types.AnySelector},
		{name: "any, alias in scope", allowed: []hosts.ID{aliasA}, queryHosts: types.AnySelector},
		{name: "any, both in scope", allowed: []hosts.ID{aliasA, nameA}, queryHosts: types.AnySelector},
		{name: "name and alias, alias in scope", allowed: []hosts.ID{aliasA}, queryHosts: nameA + "," + aliasA},
		{name: "alias, alias in scope", allowed: []hosts.ID{aliasA}, queryHosts: aliasA},
		{name: "alias, name in scope", allowed: []hosts.ID{nameA}, queryHosts: aliasA, forbidden: true},
		{name: "alias of a sensor outside the scope", allowed: []hosts.ID{nameA, aliasA}, queryHosts: aliasB, forbidden: true},
		{name: "aliases of both sensors, one sensor in scope", allowed: []hosts.ID{nameA, aliasA}, queryHosts: aliasA + "," + aliasB},
	}
	for _, tt := range tests {
		for _, mode := range runModes {
			t.Run(tt.name+"/"+mode.name, func(t *testing.T) {
				sensorA := startStubSensor(t, nameA, aliasA, 10)
				sensorB := startStubSensor(t, nameB, aliasB, 200)
				qr := newAliasedRunner(t, sensorA.addr, sensorB.addr, WithScopeEnforcement())

				args := baseArgs()
				args.QueryHosts = tt.queryHosts

				res, err := mode.run(qr, scopedCtx(&mockScope{principal: "alice", allowed: tt.allowed}), args)
				assert.Zero(t, sensorB.queries.Load(), "sensor outside the scope is queried")
				if tt.forbidden {
					requireStatus(t, err, http.StatusForbidden, "no authorized hosts in query")
					assert.Zero(t, sensorA.queries.Load())
					return
				}
				require.NoError(t, err)
				assert.Equal(t, uint64(10), res.Summary.Totals.BytesRcvd)
				assert.Equal(t, int64(1), sensorA.queries.Load())
			})
		}
	}
}

// TestAliasedSensors_ScopedErrorStaysInScope pins that an unreachable sensor is reported under
// a host ID of the scope, not under one the scope leaves out
func TestAliasedSensors_ScopedErrorStaysInScope(t *testing.T) {
	tests := []struct {
		name       string
		allowed    []hosts.ID
		queryHosts string
		reported   string
	}{
		{name: "any, alias in scope", allowed: []hosts.ID{aliasA}, queryHosts: types.AnySelector, reported: aliasA},
		{name: "name and alias, alias in scope", allowed: []hosts.ID{aliasA}, queryHosts: nameA + "," + aliasA, reported: aliasA},
		{name: "any, both in scope", allowed: []hosts.ID{aliasA, nameA}, queryHosts: types.AnySelector, reported: nameA},
	}
	for _, tt := range tests {
		for _, mode := range runModes {
			t.Run(tt.name+"/"+mode.name, func(t *testing.T) {
				qr := newAliasedRunner(t, unusedAddr(t), startStubSensor(t, nameB, aliasB, 1).addr, WithScopeEnforcement())

				args := baseArgs()
				args.QueryHosts = tt.queryHosts
				args.KeepAlive = time.Second // the SSE client does not retry a refused connection

				res, err := mode.run(qr, scopedCtx(&mockScope{principal: "alice", allowed: tt.allowed}), args)
				require.NoError(t, err)

				require.Len(t, res.HostsStatuses, 1)
				assert.Equal(t, types.StatusError, res.HostsStatuses[tt.reported].Code)
			})
		}
	}
}
