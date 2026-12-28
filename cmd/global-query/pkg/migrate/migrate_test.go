package migrate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/els0r/goProbe/v4/pkg/types"
	"github.com/els0r/goProbe/v4/plugins/querier/apiclient"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	idA = "4f1e9c0a2b7d4e6f8a1b2c3d4e5f6a7b"
	idB = "9a8b7c6d5e4f40312a1b0c9d8e7f6a5b"
)

// stubSensor answers every query with rows carrying the host IDs in rowIDs and records the
// query arguments it received
type stubSensor struct {
	addr string
	args chan query.Args
}

func startStubSensor(t *testing.T, rowIDs ...string) *stubSensor {
	t.Helper()

	res := results.New()
	res.Start()

	for i, id := range rowIDs {
		res.Rows = append(res.Rows, results.Row{
			Labels:   results.Labels{Iface: fmt.Sprintf("eth%d", i), HostID: id},
			Counters: types.Counters{BytesRcvd: 1},
		})
	}

	res.End()

	return startStubSensorResult(t, res)
}

// startStubSensorResult starts a sensor that answers every query with res
func startStubSensorResult(t *testing.T, res *results.Result) *stubSensor {
	t.Helper()

	body, err := json.Marshal(res)
	require.NoError(t, err)

	sensor := &stubSensor{args: make(chan query.Args, 1)}
	mux := http.NewServeMux()
	mux.HandleFunc(api.QueryRoute, func(w http.ResponseWriter, r *http.Request) {
		var args query.Args
		if err := json.NewDecoder(r.Body).Decode(&args); err == nil {
			select {
			case sensor.args <- args:
			default:
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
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

func migrate(t *testing.T, config string) (string, *Report) {
	t.Helper()

	out, report, err := Migrate(t.Context(), strings.NewReader(config), SensorQuery(DefaultWindow, 500*time.Millisecond), 2)
	require.NoError(t, err)

	return string(out), report
}

func TestMigrate_Converted(t *testing.T) {
	sensorA := startStubSensor(t, idA)
	sensorB := startStubSensor(t, idB, idB)

	keyFile := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(keyFile, []byte("secret\n"), 0o600))

	out, report := migrate(t, fmt.Sprintf(`# sensors
defaults: &defaults
  timeout: 10s
  key_file: %s
  addr: %s
edge-b:
  <<: *defaults
  addr: %s
  host: edge-b.example.com
`, keyFile, sensorA.addr, sensorB.addr))

	require.Equal(t, &Report{Converted: []Conversion{{Key: "defaults", HostID: idA}, {Key: "edge-b", HostID: idB}}}, report)

	// the former key is the host, an existing host is kept, the key file is not expanded
	require.Equal(t, fmt.Sprintf(`%s:
  host: defaults
  addr: %s
  key_file: %s
  timeout: 10s
%s:
  host: edge-b.example.com
  addr: %s
  key_file: %s
  timeout: 10s
`, idA, sensorA.addr, keyFile, idB, sensorB.addr, keyFile), out)

	// the output is a querier config global-query starts with
	entries, err := apiclient.ReadConfig(strings.NewReader(out))
	require.NoError(t, err)
	require.Equal(t, "defaults", entries[idA].Host)
	require.Equal(t, 10*time.Second, entries[idB].RequestTimeout)
}

func TestMigrate_SensorQuery(t *testing.T) {
	sensor := startStubSensor(t, idA)

	_, report, err := Migrate(t.Context(), strings.NewReader("edge-a:\n  addr: "+sensor.addr+"\n"), SensorQuery(48*time.Hour, 5*time.Second), 1)
	require.NoError(t, err)
	require.Len(t, report.Converted, 1)

	args := <-sensor.args
	require.Equal(t, types.IfaceName, args.Query)
	require.Equal(t, types.AnySelector, args.Ifaces)

	first, err := time.Parse(time.RFC3339, args.First)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(-48*time.Hour), first, time.Minute)
}

func TestMigrate_Unconverted(t *testing.T) {
	tests := []struct {
		name   string
		sensor func(t *testing.T) string
		reason string
	}{
		{name: "unreachable", sensor: unusedAddr, reason: "sensor unreachable"},
		{name: "no rows", sensor: func(t *testing.T) string { return startStubSensor(t).addr }, reason: "no rows in the query window"},
		{name: "query rejected", sensor: func(t *testing.T) string {
			return startStubSensorResult(t, &results.Result{
				Status: results.Status{Code: types.StatusTooManyRequests, Message: "too many concurrent requests"},
			}).addr
		}, reason: "sensor did not run the query, retry: query rejected: too many concurrent requests"},
		{name: "empty host ID", sensor: func(t *testing.T) string { return startStubSensor(t, "").addr }, reason: "empty host ID"},
		{name: "UNKNOWN", sensor: func(t *testing.T) string { return startStubSensor(t, "UNKNOWN").addr }, reason: "cannot read a machine ID"},
		{name: "uninitialized", sensor: func(t *testing.T) string { return startStubSensor(t, "uninitialized").addr }, reason: "not initialized"},
		{name: "mixed host IDs", sensor: func(t *testing.T) string { return startStubSensor(t, idA, idB).addr }, reason: "mixed host IDs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := fmt.Sprintf("edge-x:\n  addr: %s\n", tt.sensor(t))

			out, report := migrate(t, config)

			require.Empty(t, report.Converted)
			require.Len(t, report.Unconverted, 1)
			require.Equal(t, "edge-x", report.Unconverted[0].Key)
			require.Contains(t, report.Unconverted[0].Reason, tt.reason)

			// the entry stays under its key, without a host
			var entries map[string]map[string]any
			require.NoError(t, yaml.Unmarshal([]byte(out), &entries))
			require.Contains(t, entries, "edge-x")
			require.NotContains(t, entries["edge-x"], "host")
		})
	}
}

func TestMigrate_Duplicates(t *testing.T) {
	sensorA := startStubSensor(t, idA)
	sensorB := startStubSensor(t, idB)

	out, report := migrate(t, fmt.Sprintf(`edge-a:
  addr: %[1]s
edge-a-alias:
  addr: %[1]s
%[2]s:
  host: edge-b
  addr: %[3]s
edge-b-alias:
  addr: %[3]s
`, sensorA.addr, idB, sensorB.addr))

	require.Equal(t, []Conversion{{Key: "edge-a", HostID: idA}}, report.Converted)
	require.Equal(t, []string{idB}, report.Unchanged)
	require.Len(t, report.Unconverted, 2)
	require.Equal(t, "edge-a-alias", report.Unconverted[0].Key)
	require.Contains(t, report.Unconverted[0].Reason, fmt.Sprintf("already claimed by entry %q", "edge-a"))
	require.Equal(t, "edge-b-alias", report.Unconverted[1].Key)
	require.Contains(t, report.Unconverted[1].Reason, fmt.Sprintf("already claimed by entry %q", idB))

	var keys []string

	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte(out), &doc))

	for i := 0; i < len(doc.Content[0].Content); i += 2 {
		keys = append(keys, doc.Content[0].Content[i].Value)
	}

	require.Equal(t, []string{idA, "edge-a-alias", idB, "edge-b-alias"}, keys)
}

// TestMigrate_OutputLoads checks that a config the querier accepts is migrated to one it accepts,
// with the same entries except for the converted ones
func TestMigrate_OutputLoads(t *testing.T) {
	addrA, addrB, refused := startStubSensor(t, idA).addr, startStubSensor(t, idB).addr, unusedAddr(t)

	tests := []struct {
		name        string
		config      string
		converted   []Conversion
		unconverted []string
		out         string
	}{
		{
			name:        "entry without a value",
			config:      "edge-x:\nedge-a:\n  addr: " + addrA + "\n",
			converted:   []Conversion{{Key: "edge-a", HostID: idA}},
			unconverted: []string{"edge-x"},
			out:         "edge-x:\n" + idA + ":\n  host: edge-a\n  addr: " + addrA + "\n",
		},
		{
			name: "entries merged into the root",
			config: fmt.Sprintf("<<: {sensor-c: {addr: %[3]q}, sensor-b: {addr: %[2]q}, sensor-a: {addr: %[3]q}}\nsensor-a:\n  addr: %[1]s\n",
				addrA, addrB, refused),
			converted:   []Conversion{{Key: "sensor-a", HostID: idA}, {Key: "sensor-b", HostID: idB}},
			unconverted: []string{"sensor-c"},
			out: fmt.Sprintf("%s:\n  host: sensor-a\n  addr: %s\n%s:\n  host: sensor-b\n  addr: %q\nsensor-c:\n  addr: %q\n",
				idA, addrA, idB, addrB, refused),
		},
		{
			name: "aliases, comments and an empty host",
			config: fmt.Sprintf("edge-a: # first\n  host: \"\"\n  addr: &addr %s # shared\n  token: &token abc\nedge-x:\n  addr: %s\n  token: *token\nedge-y:\n  addr: *addr\n",
				addrA, refused),
			converted:   []Conversion{{Key: "edge-a", HostID: idA}},
			unconverted: []string{"edge-x", "edge-y"},
			out: fmt.Sprintf("%s:\n  host: edge-a\n  addr: %s\n  token: abc\nedge-x:\n  addr: %s\n  token: abc\nedge-y:\n  addr: %s\n",
				idA, addrA, refused, addrA),
		},
		{
			name:      "null host",
			config:    "edge-a:\n  host: ~\n  addr: " + addrA + "\n",
			converted: []Conversion{{Key: "edge-a", HostID: idA}},
			out:       idA + ":\n  host: edge-a\n  addr: " + addrA + "\n",
		},
		{
			name: "credentials that look like numbers and dates",
			config: fmt.Sprintf("edge-a:\n  addr: %s\n  key: 0123\n  token: 2024-01-02\nedge-x:\n  addr: %s\n  key: 1e5\n",
				addrA, refused),
			converted:   []Conversion{{Key: "edge-a", HostID: idA}},
			unconverted: []string{"edge-x"},
			out: fmt.Sprintf("%s:\n  host: edge-a\n  addr: %s\n  key: 0123\n  token: 2024-01-02\nedge-x:\n  addr: %s\n  key: 1e5\n",
				idA, addrA, refused),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, report := migrate(t, tt.config)

			// the output is a querier config global-query starts with, holding the same entries
			want, err := apiclient.ReadConfig(strings.NewReader(tt.config))
			require.NoError(t, err)

			for _, c := range tt.converted {
				want[c.Key].Host = c.Key
				want[c.HostID] = want[c.Key]
				delete(want, c.Key)
			}

			got, err := apiclient.ReadConfig(strings.NewReader(out))
			require.NoError(t, err)
			require.Equal(t, want, got)

			require.Equal(t, tt.out, out)
			require.Equal(t, tt.converted, report.Converted)

			var unconverted []string
			for _, u := range report.Unconverted {
				unconverted = append(unconverted, u.Key)
			}

			require.Equal(t, tt.unconverted, unconverted)
		})
	}
}

func TestMigrate_InvalidConfig(t *testing.T) {
	for name, config := range map[string]string{
		"not a mapping": "- addr: localhost:8145\n",
		"no address":    "edge-a:\n  timeout: 10s\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := Migrate(t.Context(), strings.NewReader(config), SensorQuery(DefaultWindow, time.Second), 1)
			require.Error(t, err)
		})
	}
}

func TestReport_Print(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, (&Report{
		Converted:   []Conversion{{Key: "edge-a", HostID: idA}},
		Unchanged:   []string{idB},
		Unconverted: []Unconverted{{Key: "edge-c", Reason: "sensor unreachable: refused"}},
	}).Print(&buf))

	require.Equal(t, `converted (1):
  edge-a -> `+idA+`
already keyed by host ID (1):
  `+idB+`
unconverted, left under their key (1):
  edge-c: sensor unreachable: refused
`, buf.String())
}
