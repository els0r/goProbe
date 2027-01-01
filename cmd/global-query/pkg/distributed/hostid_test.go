package distributed

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/sse"
	"github.com/els0r/goProbe/v4/internal/logtest"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/distributed"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/els0r/goProbe/v4/pkg/types"
	"github.com/els0r/goProbe/v4/plugins/querier/apiclient"
	"github.com/els0r/goProbe/v4/plugins/resolver/stringresolver"
	"github.com/els0r/telemetry/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// the machine IDs and hostnames of the stub sensors
const (
	idA, hostA = "4f1e9c0a2b7d4e6f8a1b2c3d4e5f6a7b", "edge-a"
	idB, hostB = "9a8b7c6d5e4f40312a1b0c9d8e7f6a5b", "edge-b"
)

// stubSensor answers every query on the plain and the SSE route with the same result
type stubSensor struct {
	addr    string
	queries atomic.Int64
}

// sensorResult returns the result of a sensor with machine ID hostID observing a single
// flow of bytes. The statuses the sensor sends are its own, keyed by its hostname and
// carrying a foreign entry: the runner must discard them
func sensorResult(hostname, hostID string, bytes uint64) *results.Result {
	res := makeResult(hostname, "eth0", bytes, 1)
	res.Rows[0].Labels.HostID = hostID
	res.Summary.Totals = res.Rows[0].Counters
	res.HostsStatuses[hostname] = results.Status{Code: types.StatusOK}
	res.HostsStatuses["sent-by-sensor"] = results.Status{Code: types.StatusOK}

	return res
}

func startStubSensor(t *testing.T, res *results.Result) *stubSensor {
	t.Helper()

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

// registryEntry renders a querier config entry keyed by key
func registryEntry(key, host, addr string) string {
	entry := key + ":\n"
	if host != "" {
		entry += "  host: " + host + "\n"
	}

	return entry + "  addr: " + addr + "\n  timeout: 10s\n"
}

// newRegistryRunner returns a runner on an API client querier reading the querier config
// built from entries, with the string resolver selecting by its hostnames
func newRegistryRunner(t *testing.T, entries []string, opts ...QueryOption) *QueryRunner {
	t.Helper()

	path := filepath.Join(t.TempDir(), "querier.yaml")
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(entries, "")), 0o600))

	querier, err := apiclient.New(path)
	require.NoError(t, err)

	rm := hosts.NewResolverMap()
	rm.Set(stringresolver.Type, stringresolver.NewResolver(true, stringresolver.WithRegistry(querier)))

	return NewQueryRunner(rm, querier, opts...)
}

// runArgs returns the query arguments for queryHosts in mode. In streaming mode the sensors
// are queried via SSE, too
func runArgs(queryHosts, mode string) *query.Args {
	args := baseArgs()

	args.QueryHosts = queryHosts
	if mode == "streaming" {
		args.KeepAlive = time.Second
	}

	return args
}

func TestHostIDs_RowsVerifiedAgainstQueriedHostID(t *testing.T) {
	mixed := sensorResult(hostA, idA, 10)
	mixed.Rows = append(mixed.Rows, mixed.Rows[0])
	mixed.Rows[1].Labels.HostID = idB
	mixed.Rows[1].Attributes.DstPort = 443

	noRows := results.New()
	noRows.Status = results.Status{Code: types.StatusEmpty, Message: results.ErrorNoResults.Error()}

	tests := []struct {
		name    string
		sensor  *results.Result
		code    types.Status
		message []string
		bytes   uint64
	}{
		{name: "matching host ID", sensor: sensorResult(hostA, idA, 10), code: types.StatusOK, bytes: 10},
		{name: "other host ID", sensor: sensorResult(hostA, idB, 10), code: types.StatusError, message: []string{idA, idB, "key its querier config entry by"}},
		{name: "mixed host IDs", sensor: mixed, code: types.StatusError, message: []string{idA, idB, "mixed host IDs"}},
		{name: "no host ID", sensor: sensorResult(hostA, "", 10), code: types.StatusError, message: []string{idA, "no host ID"}},
		{name: "no rows", sensor: noRows, code: types.StatusEmpty, message: []string{results.ErrorNoResults.Error()}},
	}
	for _, tt := range tests {
		for _, mode := range runModes {
			t.Run(tt.name+"/"+mode.name, func(t *testing.T) {
				sensor := startStubSensor(t, tt.sensor)
				qr := newRegistryRunner(t, []string{registryEntry(idA, hostA, sensor.addr)})

				res, err := mode.run(qr, t.Context(), runArgs(idA, mode.name))
				require.NoError(t, err)

				require.Len(t, res.HostsStatuses, 1)
				status := res.HostsStatuses[idA]
				require.Equal(t, tt.code, status.Code)
				require.Equal(t, hostA, status.Host)

				for _, part := range tt.message {
					require.Contains(t, status.Message, part)
				}

				// a dropped result contributes neither rows nor totals
				require.Equal(t, tt.bytes, res.Summary.Totals.BytesRcvd)

				if tt.bytes == 0 {
					require.Empty(t, res.Rows)
					require.Zero(t, res.Summary.Hits.Total)

					return
				}

				require.Len(t, res.Rows, 1)
				require.Equal(t, idA, res.Rows[0].Labels.HostID)
			})
		}
	}
}

// TestHostIDs_SensorListedTwice_CountedOnce pins that a sensor registered under its machine ID
// and a former key answers under its machine ID only: its traffic is counted once and the
// former key fails, naming the host ID to key its entry by
func TestHostIDs_SensorListedTwice_CountedOnce(t *testing.T) {
	const (
		bytesA, bytesB = 10, 200
		formerKey      = "sensor-a"
	)

	tests := []struct {
		name       string
		queryHosts string
		bytes      uint64
		statuses   map[string]types.Status
	}{
		{
			name: "any", queryHosts: types.AnySelector, bytes: bytesA + bytesB,
			statuses: map[string]types.Status{idA: types.StatusOK, formerKey: types.StatusError, idB: types.StatusOK},
		},
		{
			name: "both keys", queryHosts: idA + "," + formerKey, bytes: bytesA,
			statuses: map[string]types.Status{idA: types.StatusOK, formerKey: types.StatusError},
		},
		{
			name: "former key only", queryHosts: formerKey, bytes: 0,
			statuses: map[string]types.Status{formerKey: types.StatusError},
		},
	}
	// the former key reaches the sensor under the same address, or under a DNS name for its IP:
	// either way the sensor is counted once, by identity, not by endpoint
	formerAddrs := []struct {
		name string
		addr func(addr string) string
	}{
		{name: "same address", addr: func(addr string) string { return addr }},
		{name: "IP and DNS name", addr: func(addr string) string {
			_, port, err := net.SplitHostPort(addr)
			require.NoError(t, err)

			return net.JoinHostPort("localhost", port)
		}},
	}

	for _, tt := range tests {
		for _, former := range formerAddrs {
			for _, mode := range runModes {
				t.Run(tt.name+"/"+former.name+"/"+mode.name, func(t *testing.T) {
					sensorA := startStubSensor(t, sensorResult(hostA, idA, bytesA))
					sensorB := startStubSensor(t, sensorResult(hostB, idB, bytesB))
					qr := newRegistryRunner(t, []string{
						registryEntry(idA, hostA, sensorA.addr),
						registryEntry(formerKey, "", former.addr(sensorA.addr)),
						registryEntry(idB, hostB, sensorB.addr),
					})

					res, err := mode.run(qr, t.Context(), runArgs(tt.queryHosts, mode.name))
					require.NoError(t, err)

					statuses := make(map[string]types.Status, len(res.HostsStatuses))
					for id, status := range res.HostsStatuses {
						statuses[id] = status.Code
					}

					assert.Equal(t, tt.statuses, statuses)
					assert.Contains(t, res.HostsStatuses[formerKey].Message, fmt.Sprintf("key its querier config entry by %q", idA))
					assert.Equal(t, tt.bytes, res.Summary.Totals.BytesRcvd, "total bytes")

					var rowBytes uint64
					for _, row := range res.Rows {
						rowBytes += row.Counters.BytesRcvd
					}

					assert.Equal(t, tt.bytes, rowBytes, "bytes in rows")
				})
			}
		}
	}
}

// partialSnapshot is the state of a streamed partial result at the time it was sent
type partialSnapshot struct {
	hostIDs []string
	bytes   uint64
}

// TestHostIDs_PartialResults_NeverIncludeDroppedData pins that a result failing verification
// contributes to no partial result: neither its rows nor its totals are ever streamed
func TestHostIDs_PartialResults_NeverIncludeDroppedData(t *testing.T) {
	rm := hosts.NewResolverMap()
	rm.Set("string", &mockResolver{out: hosts.Hosts{"h1", "h2", "h3"}})

	sq := &scriptedQuerier{rc: make(chan *results.Result, 3), kc: make(chan struct{})}
	qr := NewQueryRunner(rm, sq)

	// h1 answers with the rows of another sensor, h2 answers correctly, h3 with mixed IDs
	foreign := makeResult("h1", "eth0", 1000, 1)
	foreign.Rows[0].Labels.HostID = "h9"
	foreign.Summary.Totals = foreign.Rows[0].Counters

	valid := makeResult("h2", "eth0", 20, 1)
	valid.Summary.Totals = valid.Rows[0].Counters

	mixed := makeResult("h3", "eth0", 300, 1)
	mixed.Rows = append(mixed.Rows, mixed.Rows[0])
	mixed.Rows[1].Labels.HostID = "h9"
	mixed.Rows[1].Attributes.DstPort = 443
	mixed.Summary.Totals = mixed.Rows[0].Counters

	sq.rc <- foreign

	sq.rc <- valid

	sq.rc <- mixed

	close(sq.rc)
	close(sq.kc)

	var partials []partialSnapshot

	send := sse.Sender(func(msg sse.Message) error {
		partial, ok := msg.Data.(*api.PartialResult)
		if !ok {
			return nil
		}

		snapshot := partialSnapshot{bytes: partial.Summary.Totals.BytesRcvd}
		for _, row := range partial.Rows {
			snapshot.hostIDs = append(snapshot.hostIDs, row.Labels.HostID)
		}

		partials = append(partials, snapshot)

		return nil
	})

	res, err := qr.RunStreaming(t.Context(), runArgs("h1,h2,h3", "plain"), send)
	require.NoError(t, err)

	require.Equal(t, []partialSnapshot{{hostIDs: []string{"h2"}, bytes: 20}}, partials)
	require.Equal(t, uint64(20), res.Summary.Totals.BytesRcvd)
	require.Len(t, res.Rows, 1)
	require.Equal(t, types.StatusError, res.HostsStatuses["h1"].Code)
	require.Equal(t, types.StatusOK, res.HostsStatuses["h2"].Code)
	require.Equal(t, types.StatusError, res.HostsStatuses["h3"].Code)
}

// TestHostIDs_HostsStatusesWrittenByRunner pins that hosts_statuses holds one entry per queried
// host ID, labelled with the registered hostname, and nothing the sensors send
func TestHostIDs_HostsStatusesWrittenByRunner(t *testing.T) {
	for _, mode := range runModes {
		t.Run(mode.name, func(t *testing.T) {
			// a sensor without data in the queried time range keeps the status it reports
			missingData := results.New()
			missingData.Status = results.Status{Code: types.StatusMissingData, Message: results.ErrorDataMissing.Error()}
			missingData.HostsStatuses["edge-c"] = results.Status{Code: types.StatusOK}

			sensorA := startStubSensor(t, sensorResult(hostA, idA, 10))
			sensorC := startStubSensor(t, missingData)
			qr := newRegistryRunner(t, []string{
				registryEntry(idA, hostA, sensorA.addr),
				registryEntry(idB, hostB, unusedAddr(t)),
				registryEntry("missing-data-id", "edge-c", sensorC.addr),
				registryEntry("unlabelled-id", "", unusedAddr(t)),
			})

			args := runArgs(types.AnySelector, mode.name)
			args.KeepAlive = time.Second // the SSE client does not retry a refused connection

			res, err := mode.run(qr, t.Context(), args)
			require.NoError(t, err)

			require.Len(t, res.HostsStatuses, 4)
			require.Equal(t, results.Status{Code: types.StatusOK, Host: hostA}, res.HostsStatuses[idA])
			require.Equal(t, results.Status{Code: types.StatusMissingData, Message: results.ErrorDataMissing.Error(), Host: "edge-c"},
				res.HostsStatuses["missing-data-id"])
			require.Equal(t, types.StatusError, res.HostsStatuses[idB].Code)
			require.Equal(t, hostB, res.HostsStatuses[idB].Host)
			require.NotEmpty(t, res.HostsStatuses[idB].Message)
			require.Equal(t, types.StatusError, res.HostsStatuses["unlabelled-id"].Code)
			require.Empty(t, res.HostsStatuses["unlabelled-id"].Host)
		})
	}
}

// TestHostIDs_RejectedQuery_ReportedAsError pins that a sensor which answers without having run
// the query, as goProbe does at its limit of concurrent queries, is not taken for one without data
func TestHostIDs_RejectedQuery_ReportedAsError(t *testing.T) {
	tests := []struct {
		name    string
		status  results.Status
		message string
	}{
		{
			name:    "too many concurrent requests",
			status:  results.Status{Code: types.StatusTooManyRequests, Message: "too many concurrent requests"},
			message: "too many concurrent requests",
		},
		{
			name:    "status without message",
			status:  results.Status{Code: types.StatusTooManyRequests},
			message: string(types.StatusTooManyRequests),
		},
	}
	for _, tt := range tests {
		for _, mode := range runModes {
			t.Run(tt.name+"/"+mode.name, func(t *testing.T) {
				sensorA := startStubSensor(t, &results.Result{Status: tt.status})
				sensorB := startStubSensor(t, sensorResult(hostB, idB, 20))
				qr := newRegistryRunner(t, []string{
					registryEntry(idA, hostA, sensorA.addr),
					registryEntry(idB, hostB, sensorB.addr),
				})

				res, err := mode.run(qr, t.Context(), runArgs(idA+","+idB, mode.name))
				require.NoError(t, err)

				require.Len(t, res.HostsStatuses, 2)
				require.Equal(t, types.StatusError, res.HostsStatuses[idA].Code)
				require.Contains(t, res.HostsStatuses[idA].Message, tt.message)
				require.Equal(t, hostA, res.HostsStatuses[idA].Host)

				// the other sensor's answer is unaffected
				require.Equal(t, results.Status{Code: types.StatusOK, Host: hostB}, res.HostsStatuses[idB])
				require.Len(t, res.Rows, 1)
				require.Equal(t, idB, res.Rows[0].Labels.HostID)
				require.Equal(t, uint64(20), res.Summary.Totals.BytesRcvd)
			})
		}
	}
}

func TestHostIDs_HostnameSelector(t *testing.T) {
	const (
		idA2 = "0c1d2e3f405162738495a6b7c8d9e0f1"
		// sensor C's host ID is sensor D's hostname
		idC, hostC = "edge-c", "edge-z"
		idD, hostD = "7e6d5c4b3a2910f8e7d6c5b4a3928170", idC
	)

	ok := types.StatusOK

	tests := []struct {
		name       string
		queryHosts string
		allowed    []hosts.ID
		queried    map[string]types.Status
		forbidden  bool
	}{
		{name: "hostname", queryHosts: hostB, queried: map[string]types.Status{idB: ok}},
		{name: "hostname registered twice", queryHosts: hostA, queried: map[string]types.Status{idA: ok, idA2: ok}},
		{name: "hostname and host ID", queryHosts: hostA + "," + idB, queried: map[string]types.Status{idA: ok, idA2: ok, idB: ok}},
		{name: "unknown token passes through as host ID", queryHosts: "nowhere," + hostB, queried: map[string]types.Status{"nowhere": types.StatusError, idB: ok}},
		{name: "host ID wins over hostname", queryHosts: idC, queried: map[string]types.Status{idC: ok}},
		{name: "scoped hostname", queryHosts: hostA, allowed: []hosts.ID{idA, idB}, queried: map[string]types.Status{idA: ok}},
		{name: "scoped hostname outside the scope", queryHosts: hostA, allowed: []hosts.ID{idB}, forbidden: true},
	}
	for _, tt := range tests {
		for _, mode := range runModes {
			t.Run(tt.name+"/"+mode.name, func(t *testing.T) {
				sensorA := startStubSensor(t, sensorResult(hostA, idA, 10))
				sensorA2 := startStubSensor(t, sensorResult(hostA, idA2, 20))
				sensorB := startStubSensor(t, sensorResult(hostB, idB, 200))
				sensorC := startStubSensor(t, sensorResult(hostC, idC, 3000))
				sensorD := startStubSensor(t, sensorResult(hostD, idD, 40000))

				var opts []QueryOption

				ctx := t.Context()

				if tt.allowed != nil {
					opts = append(opts, WithScopeEnforcement())
					ctx = scopedCtx(&mockScope{principal: "alice", allowed: tt.allowed})
				}

				qr := newRegistryRunner(t, []string{
					registryEntry(idA, hostA, sensorA.addr),
					registryEntry(idA2, hostA, sensorA2.addr),
					registryEntry(idB, hostB, sensorB.addr),
					registryEntry(idC, hostC, sensorC.addr),
					registryEntry(idD, hostD, sensorD.addr),
				}, opts...)

				res, err := mode.run(qr, ctx, runArgs(tt.queryHosts, mode.name))
				if tt.forbidden {
					requireStatus(t, err, http.StatusForbidden, "no authorized hosts in query")
					require.Zero(t, sensorA.queries.Load()+sensorA2.queries.Load()+sensorB.queries.Load()+
						sensorC.queries.Load()+sensorD.queries.Load())

					return
				}

				require.NoError(t, err)

				queried := make(map[string]types.Status, len(res.HostsStatuses))
				for id, status := range res.HostsStatuses {
					queried[id] = status.Code
				}

				require.Equal(t, tt.queried, queried)
			})
		}
	}
}

// TestHostIDs_ResultsOutsideQueriedListDiscarded pins that a result labelled with a host ID
// that was not queried, or a second result for a host ID, is discarded, and that a queried
// host ID without a result is reported as an error
func TestHostIDs_ResultsOutsideQueriedListDiscarded(t *testing.T) {
	for _, mode := range runModes {
		t.Run(mode.name, func(t *testing.T) {
			rm := hosts.NewResolverMap()
			rm.Set("string", &mockResolver{out: hosts.Hosts{"h1", "h2"}})

			sq := &scriptedQuerier{rc: make(chan *results.Result, 3), kc: make(chan struct{})}
			qr := NewQueryRunner(rm, sq)

			sq.rc <- makeResult("h1", "eth0", 10, 1)

			sq.rc <- makeResult("h1", "eth1", 20, 1)

			sq.rc <- makeResult("intruder", "eth0", 300, 1)

			close(sq.rc)
			close(sq.kc)

			res, err := mode.run(qr, t.Context(), runArgs("h1,h2", "plain"))
			require.NoError(t, err)

			require.Len(t, res.HostsStatuses, 2)
			require.Equal(t, types.StatusOK, res.HostsStatuses["h1"].Code)
			require.Equal(t, results.Status{Code: types.StatusError, Message: errNoResult.Error()}, res.HostsStatuses["h2"])
			require.Len(t, res.Rows, 1)
			require.Equal(t, uint64(10), res.Rows[0].Counters.BytesRcvd)
		})
	}
}

// registeredScriptedQuerier is a scriptedQuerier whose configuration registers a hostname
// for each host ID
type registeredScriptedQuerier struct {
	*scriptedQuerier

	hostnames map[hosts.ID]string
}

func (r *registeredScriptedQuerier) HostIDsFor(hostname string) hosts.Hosts {
	var ids hosts.Hosts

	for id, name := range r.hostnames {
		if name == hostname {
			ids = append(ids, id)
		}
	}

	return ids
}

func (r *registeredScriptedQuerier) HostnameOf(id hosts.ID) (string, bool) {
	hostname, registered := r.hostnames[id]

	return hostname, registered
}

// TestHostIDs_Canceled_UnansweredReportedNoLateData pins that a query canceled while sensors
// are still answering keeps the results accepted before the cancellation, reports every
// queried host ID still without a result as an error labelled with its registered hostname,
// takes no result after the cancellation and streams no partial result after it
func TestHostIDs_Canceled_UnansweredReportedNoLateData(t *testing.T) {
	const (
		hostH1, hostH2 = "edge-1", "edge-2"
		bytesH1        = 10
	)

	tests := []struct {
		name     string
		answered bool
	}{
		{name: "after one answer", answered: true},
		{name: "before any answer"},
	}
	for _, tt := range tests {
		for _, mode := range []string{"plain", "streaming"} {
			t.Run(tt.name+"/"+mode, func(t *testing.T) {
				rm := hosts.NewResolverMap()
				rm.Set("string", &mockResolver{out: hosts.Hosts{"h1", "h2"}})

				// unbuffered: a send returns only once the runner took the result, and the
				// runner sees no result pending when the query is canceled
				rc := make(chan *results.Result)
				kc := make(chan struct{})
				sq := &registeredScriptedQuerier{
					scriptedQuerier: &scriptedQuerier{rc: rc, kc: kc},
					hostnames:       map[hosts.ID]string{"h1": hostH1, "h2": hostH2},
				}
				qr := NewQueryRunner(rm, sq)

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				var (
					canceled       atomic.Bool
					partials       []partialSnapshot
					lateParts      atomic.Int64
					partialEmitted = make(chan struct{}, 1)
				)

				send := sse.Sender(func(msg sse.Message) error {
					partial, ok := msg.Data.(*api.PartialResult)
					if !ok {
						return nil
					}

					if canceled.Load() {
						lateParts.Add(1)
					}

					snapshot := partialSnapshot{bytes: partial.Summary.Totals.BytesRcvd}
					for _, row := range partial.Rows {
						snapshot.hostIDs = append(snapshot.hostIDs, row.Labels.HostID)
					}

					partials = append(partials, snapshot)

					partialEmitted <- struct{}{}

					return nil
				})

				go func() {
					if tt.answered {
						valid := makeResult("h1", "eth0", bytesH1, 1)
						valid.Summary.Totals = valid.Rows[0].Counters

						rc <- valid

						// in streaming mode the result is fully processed once its partial
						// result is out
						if mode == "streaming" {
							<-partialEmitted
						}
					}

					canceled.Store(true)
					cancel()
				}()

				var (
					res *results.Result
					err error
				)

				if mode == "streaming" {
					res, err = qr.RunStreaming(ctx, runArgs("h1,h2", "plain"), send)
				} else {
					res, err = qr.Run(ctx, runArgs("h1,h2", "plain"))
				}

				require.NoError(t, err)

				// the runner no longer takes results: a late one for h2 finds no reader
				late := makeResult("h2", "eth0", 1000, 1)
				late.Summary.Totals = late.Rows[0].Counters

				select {
				case rc <- late:
					t.Fatal("runner took a result after the query was canceled")
				default:
				}

				require.Zero(t, lateParts.Load(), "partial results streamed after the cancellation")
				require.Len(t, res.HostsStatuses, 2)
				require.Equal(t, results.Status{
					Code: types.StatusError, Message: errNoResult.Error(), Host: hostH2,
				}, res.HostsStatuses["h2"])

				if !tt.answered {
					require.Equal(t, results.Status{
						Code: types.StatusError, Message: errNoResult.Error(), Host: hostH1,
					}, res.HostsStatuses["h1"])
					require.Empty(t, res.Rows)
					require.Zero(t, res.Summary.Totals.BytesRcvd)
					require.Empty(t, partials)

					return
				}

				require.Equal(t, results.Status{Code: types.StatusOK, Host: hostH1}, res.HostsStatuses["h1"])
				require.Len(t, res.Rows, 1)
				require.Equal(t, "h1", res.Rows[0].Labels.HostID)
				require.Equal(t, uint64(bytesH1), res.Summary.Totals.BytesRcvd)

				if mode == "streaming" {
					require.Equal(t, []partialSnapshot{{hostIDs: []string{"h1"}, bytes: bytesH1}}, partials)
				}
			})
		}
	}
}

// hostnameRecord is the structured view of the hostname mismatch warning
type hostnameRecord struct {
	Level          string `json:"level"`
	Msg            string `json:"msg"`
	HostID         string `json:"host_id"`
	RegisteredHost string `json:"registered_host"`
	ReportedHost   string `json:"reported_host"`
}

const msgHostnameMismatch = "sensor reports a hostname other than the one registered for its host ID"

func TestHostIDs_HostnameMismatch_WarnedRowsKept(t *testing.T) {
	records := logtest.Capture[hostnameRecord](t, logging.LevelInfo)

	sensor := startStubSensor(t, sensorResult("renamed-edge-a", idA, 10))
	qr := newRegistryRunner(t, []string{registryEntry(idA, hostA, sensor.addr)})

	res, err := qr.Run(t.Context(), runArgs(idA, "plain"))
	require.NoError(t, err)

	// the rows are not rewritten
	require.Len(t, res.Rows, 1)
	require.Equal(t, "renamed-edge-a", res.Rows[0].Labels.Hostname)
	require.Equal(t, results.Status{Code: types.StatusOK, Host: hostA}, res.HostsStatuses[idA])

	var warnings []hostnameRecord

	for _, rec := range records() {
		if rec.Msg == msgHostnameMismatch {
			warnings = append(warnings, rec)
		}
	}

	require.Equal(t, []hostnameRecord{{
		Level: "warn", Msg: msgHostnameMismatch, HostID: idA, RegisteredHost: hostA, ReportedHost: "renamed-edge-a",
	}}, warnings)
}

func TestHostIDs_HostnameMatch_NotWarned(t *testing.T) {
	records := logtest.Capture[hostnameRecord](t, logging.LevelDebug)

	sensor := startStubSensor(t, sensorResult(hostA, idA, 10))
	qr := newRegistryRunner(t, []string{registryEntry(idA, hostA, sensor.addr)})

	_, err := qr.Run(t.Context(), runArgs(idA, "plain"))
	require.NoError(t, err)

	for _, rec := range records() {
		require.NotEqual(t, msgHostnameMismatch, rec.Msg)
	}
}

// A querier need not keep a registry. Its results are verified all the same, with no
// registered hostname to label statuses with or to compare the reported one to
func TestHostIDs_QuerierWithoutRegistry_VerifiedUnlabelled(t *testing.T) {
	type record struct {
		Msg    string `json:"msg"`
		HostID string `json:"host_id"`
	}

	records := logtest.Capture[record](t, logging.LevelInfo)

	// queriers label a result with the host ID it was queried under, not with a hostname
	match := sensorResult(hostA, idA, 10)
	match.Hostname = idA

	mismatch := sensorResult(hostB, idA, 20)
	mismatch.Hostname = idB

	resChan := make(chan *results.Result, 2)
	resChan <- match
	resChan <- mismatch
	close(resChan)

	querier := &scriptedQuerier{rc: resChan}
	require.NotImplements(t, (*distributed.QuerierRegistry)(nil), querier)

	resolvers := hosts.NewResolverMap()
	resolvers.Set(stringresolver.Type, stringresolver.NewResolver(true))

	res, err := NewQueryRunner(resolvers, querier).Run(t.Context(), runArgs(idA+","+idB, "plain"))
	require.NoError(t, err)

	require.Len(t, res.Rows, 1)
	require.Equal(t, hostA, res.Rows[0].Labels.Hostname)

	require.Len(t, res.HostsStatuses, 2)
	require.Equal(t, results.Status{Code: types.StatusOK}, res.HostsStatuses[idA])
	require.Equal(t, types.StatusError, res.HostsStatuses[idB].Code)
	require.Contains(t, res.HostsStatuses[idB].Message, idA)
	require.Contains(t, res.HostsStatuses[idB].Message, idB)
	require.Empty(t, res.HostsStatuses[idB].Host)

	// the log names the sensor by the host ID it was queried under
	var dropped []string

	for _, rec := range records() {
		require.NotEqual(t, msgHostnameMismatch, rec.Msg)

		if rec.Msg == "dropping result" {
			dropped = append(dropped, rec.HostID)
		}
	}

	require.Equal(t, []string{idB}, dropped)
}
