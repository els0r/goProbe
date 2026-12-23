package cmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/els0r/goProbe/v4/cmd/global-query/pkg/conf"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/els0r/goProbe/v4/pkg/types"
	"github.com/els0r/goProbe/v4/plugins/querier/apiclient"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

// the machine IDs and hostnames of the stub sensors. The test authorizer scopes every
// principal to host ID h2, the machine ID of sensor B
const (
	sensorIDA, sensorHostA = "4f1e9c0a2b7d4e6f8a1b2c3d4e5f6a7b", "edge-a"
	sensorIDB, sensorHostB = "h2", "edge-b"
)

// startStubSensor serves a sensor with machine ID hostID observing a single flow of bytes on
// the plain and the SSE query route. The statuses it sends carry a foreign entry
func startStubSensor(t *testing.T, hostname, hostID string, bytes uint64) string {
	t.Helper()

	res := results.New()
	res.Start()
	res.Hostname = hostname
	res.Rows = results.Rows{{
		Labels:     results.Labels{Iface: "eth0", Hostname: hostname, HostID: hostID},
		Attributes: results.Attributes{DstPort: 80},
		Counters:   types.Counters{BytesRcvd: bytes, PacketsRcvd: 1},
	}}
	res.Summary.Interfaces = []string{"eth0"}
	res.Summary.Totals = res.Rows[0].Counters
	res.Summary.Hits.Total = 1
	res.HostsStatuses[hostname] = results.Status{Code: types.StatusOK}
	res.HostsStatuses["sent-by-sensor"] = results.Status{Code: types.StatusOK}

	body, err := json.Marshal(res)
	require.NoError(t, err)

	mux := http.NewServeMux()
	mux.HandleFunc(api.QueryRoute, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	mux.HandleFunc(api.SSEQueryRoute, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", api.StreamEventFinalResult, body)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return srv.Listener.Addr().String()
}

// configureRegistryServer configures a server on the API client querier reading querierConfig
func configureRegistryServer(t *testing.T, authorizerType, querierConfig string) {
	t.Helper()

	configureServer(t, authorizerType)

	path := filepath.Join(t.TempDir(), "querier.yaml")
	require.NoError(t, os.WriteFile(path, []byte(querierConfig), 0o600))
	viper.Set(conf.QuerierType, apiclient.Name)
	viper.Set(conf.QuerierConfig, path)
}

// postQuery posts a query for queryHosts to route and returns the status code and the final
// result. On the SSE route, the final result is the payload of the final result event
func postQuery(t *testing.T, client *http.Client, route, queryHosts string, header http.Header) (int, *results.Result) {
	t.Helper()

	args := query.Args{Query: "sip", Ifaces: "eth0", Format: "json", QueryHosts: queryHosts}
	if route == api.SSEQueryRoute {
		args.KeepAlive = time.Second
	}

	payload, err := json.Marshal(args)
	require.NoError(t, err)

	req, err := http.NewRequest(http.MethodPost, "http://unix"+route, bytes.NewReader(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	for name, values := range header {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}

	resp, err := client.Do(req)
	require.NoError(t, err)

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}

	data := body

	if route == api.SSEQueryRoute {
		var event api.StreamEventType

		event, data = lastEvent(t, body)
		if event == api.StreamEventQueryError {
			var queryErr struct {
				Status int `json:"status"`
			}
			require.NoError(t, json.Unmarshal(data, &queryErr))

			return queryErr.Status, nil
		}

		require.Equal(t, api.StreamEventFinalResult, event)
	}

	res := new(results.Result)
	require.NoError(t, json.Unmarshal(data, res), string(body))

	return resp.StatusCode, res
}

// lastEvent returns the type and data of the last event of an SSE stream
func lastEvent(t *testing.T, stream []byte) (event api.StreamEventType, data []byte) {
	t.Helper()

	var name string

	scanner := bufio.NewScanner(bytes.NewReader(stream))
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)

	for scanner.Scan() {
		line := scanner.Text()
		if value, ok := strings.CutPrefix(line, "event: "); ok {
			name = value
			continue
		}

		if value, ok := strings.CutPrefix(line, "data: "); ok {
			event, data = api.StreamEventType(name), []byte(value)
		}
	}

	require.NoError(t, scanner.Err())
	require.NotNil(t, data, "no event in stream %q", stream)

	return event, data
}

// TestServer_HostIDs_OverHTTP pins over both query routes that hosts_statuses is keyed by the
// queried host IDs and written by global-query, and that a sensor answering under a host ID
// other than its own contributes nothing
func TestServer_HostIDs_OverHTTP(t *testing.T) {
	for _, route := range []string{api.QueryRoute, api.SSEQueryRoute} {
		t.Run(route, func(t *testing.T) {
			addrA := startStubSensor(t, sensorHostA, sensorIDA, 10)
			addrB := startStubSensor(t, sensorHostB, sensorIDB, 200)
			configureRegistryServer(t, "", fmt.Sprintf(`%s:
  host: %s
  addr: %s
%s:
  host: %s
  addr: %s
# a former key of sensor A
%s:
  addr: %s
`, sensorIDA, sensorHostA, addrA, sensorIDB, sensorHostB, addrB, sensorHostA, addrA))
			client := startConfiguredServer(t)

			status, res := postQuery(t, client, route, types.AnySelector, nil)
			require.Equal(t, http.StatusOK, status)

			require.Equal(t, results.HostsStatuses{
				sensorIDA: {Code: types.StatusOK, Host: sensorHostA},
				sensorIDB: {Code: types.StatusOK, Host: sensorHostB},
				sensorHostA: {
					Code:    types.StatusError,
					Message: fmt.Sprintf("sensor reports host ID %q, queried as %q: key its querier config entry by %q", sensorIDA, sensorHostA, sensorIDA),
				},
			}, res.HostsStatuses)
			require.Equal(t, uint64(210), res.Summary.Totals.BytesRcvd, "sensor A counted once")
			require.Len(t, res.Rows, 2)
		})
	}
}

// TestServer_HostnameSelector_OverHTTP pins that a hostname selects the host IDs registered with
// it, and that a scope applies to the host IDs it resolves to
func TestServer_HostnameSelector_OverHTTP(t *testing.T) {
	tests := []struct {
		name       string
		authorizer string
		queryHosts string
		status     int
		queried    []string
	}{
		{name: "hostname", queryHosts: sensorHostA, status: http.StatusOK, queried: []string{sensorIDA}},
		{name: "scoped hostname in scope", authorizer: testAuthorizerType, queryHosts: sensorHostB + "," + sensorHostA, status: http.StatusOK, queried: []string{sensorIDB}},
		{name: "scoped hostname outside the scope", authorizer: testAuthorizerType, queryHosts: sensorHostA, status: http.StatusForbidden},
	}
	for _, tt := range tests {
		for _, route := range []string{api.QueryRoute, api.SSEQueryRoute} {
			t.Run(tt.name+route, func(t *testing.T) {
				addrA := startStubSensor(t, sensorHostA, sensorIDA, 10)
				addrB := startStubSensor(t, sensorHostB, sensorIDB, 200)
				configureRegistryServer(t, tt.authorizer, fmt.Sprintf(`%s:
  host: %s
  addr: %s
%s:
  host: %s
  addr: %s
`, sensorIDA, sensorHostA, addrA, sensorIDB, sensorHostB, addrB))
				client := startConfiguredServer(t)

				header := http.Header{}
				header.Set(testPrincipalHdr, "alice")

				status, res := postQuery(t, client, route, tt.queryHosts, header)
				require.Equal(t, tt.status, status)

				if tt.status != http.StatusOK {
					return
				}

				var queried []string

				for id, hostStatus := range res.HostsStatuses {
					require.Equal(t, types.StatusOK, hostStatus.Code, id)
					queried = append(queried, id)
				}

				require.ElementsMatch(t, tt.queried, queried)
			})
		}
	}
}

func TestNewAPIServer_UnknownHostIDKey_Refused(t *testing.T) {
	configureRegistryServer(t, "", "UNKNOWN:\n  host: edge-a\n  addr: localhost:8145\n")

	srv, err := newAPIServer(t.Context(), "localhost:0")
	require.ErrorIs(t, err, apiclient.ErrUnknownHostID)
	require.Nil(t, srv)
}
