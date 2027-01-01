package apiclient

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/els0r/goProbe/v4/pkg/api/goprobe/client"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestNew_KeyFile(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "client.key")
	require.NoError(t, os.WriteFile(keyFile, []byte(testKey+"\n"), 0o400))

	tests := []struct {
		name     string
		cfg      string
		expected map[string]string // host -> key
		err      error
	}{
		{
			name: "key_file fills key",
			cfg: `
sensor-a:
  addr: https://sensor-a.example.com:8145
  key_file: ` + keyFile + `
sensor-b:
  addr: https://192.0.2.10:8145
  key: ` + testKey + `
sensor-c:
  addr: "[2001:db8::10]:8145"
`,
			expected: map[string]string{"sensor-a": testKey, "sensor-b": testKey, "sensor-c": ""},
		},
		{
			name: "key and key_file",
			cfg: `
sensor-a:
  addr: https://sensor-a.example.com:8145
  key: ` + testKey + `
  key_file: ` + keyFile + `
`,
			err: client.ErrKeyAndKeyFile,
		},
		{
			name: "missing key_file",
			cfg: `
sensor-a:
  addr: https://sensor-a.example.com:8145
  key_file: ` + keyFile + `.missing
`,
			err: os.ErrNotExist,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "querier.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tt.cfg), 0o600))

			q, err := New(path)
			if tt.err != nil {
				require.ErrorIs(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			keys := make(map[string]string, len(q.APIEndpoints))
			for host, cfg := range q.APIEndpoints {
				keys[host] = cfg.Key
			}
			assert.Equal(t, tt.expected, keys)
		})
	}
}

func TestNew_ValidatesEndpoints(t *testing.T) {
	tests := []struct {
		name string
		cfg  string
		err  error
	}{
		{name: "scheme https", cfg: "sensor-a:\n  addr: sensor-a.example.com:8145\n  scheme: https\n"},
		{name: "unsupported scheme", cfg: "sensor-a:\n  addr: sensor-a.example.com:8145\n  scheme: httpss\n", err: client.ErrUnsupportedScheme},
		{name: "missing addr", cfg: "sensor-a:\n  scheme: https\n", err: client.ErrorEmptyAddress},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "querier.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tt.cfg), 0o600))

			_, err := New(path)
			if tt.err != nil {
				require.ErrorIs(t, err, tt.err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func writeConfig(t *testing.T, cfg string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "querier.yaml")
	require.NoError(t, os.WriteFile(path, []byte(cfg), 0o600))

	return path
}

func TestNew_RegistryEntry(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "client.key")
	require.NoError(t, os.WriteFile(keyFile, []byte(testKey+"\n"), 0o400))

	q, err := New(writeConfig(t, `
e27dee39203a4c5f8f1e1c2b3a4d5e6f:
  host: edge-zrh-1
  addr: 192.0.2.10:8145
  scheme: https
  key_file: `+keyFile+`
  timeout: 10s
  log: true
77ab01c4f5e64c3a9b8d7e6f5a4b3c2d:
  host: edge-fra-2
  addr: 192.0.2.20:8145
  token: secret-token
0c0ffee0c0ffee0c0ffee0c0ffee0c0f:
  addr: 192.0.2.30:8145
`))
	require.NoError(t, err)

	assert.Equal(t, map[hosts.ID]*Entry{
		"e27dee39203a4c5f8f1e1c2b3a4d5e6f": {Host: "edge-zrh-1", Config: client.Config{
			Addr: "192.0.2.10:8145", Scheme: "https", Key: testKey, RequestTimeout: 10 * time.Second, Log: true,
		}},
		"77ab01c4f5e64c3a9b8d7e6f5a4b3c2d": {Host: "edge-fra-2", Config: client.Config{
			Addr: "192.0.2.20:8145", Token: "secret-token",
		}},
		"0c0ffee0c0ffee0c0ffee0c0ffee0c0f": {Config: client.Config{Addr: "192.0.2.30:8145"}},
	}, q.APIEndpoints)
}

func TestNew_UnknownKeyRefused(t *testing.T) {
	_, err := New(writeConfig(t, "UNKNOWN:\n  host: edge-zrh-1\n  addr: 192.0.2.10:8145\n"))
	require.ErrorIs(t, err, ErrUnknownHostID)
	require.ErrorContains(t, err, `"UNKNOWN" is not a host ID`)
}

func TestRegistry(t *testing.T) {
	q, err := New(writeConfig(t, `
id-b: {host: edge-1, addr: 192.0.2.2:8145}
id-a: {host: edge-1, addr: 192.0.2.1:8145}
id-c: {host: edge-2, addr: 192.0.2.3:8145}
id-d: {addr: 192.0.2.4:8145}
id-e:
`))
	require.NoError(t, err)

	t.Run("hostname to host IDs", func(t *testing.T) {
		assert.Equal(t, hosts.Hosts{"id-a", "id-b"}, q.HostIDsFor("edge-1"), "duplicate hostname")
		assert.Equal(t, hosts.Hosts{"id-c"}, q.HostIDsFor("edge-2"))
		assert.Empty(t, q.HostIDsFor("edge-3"), "unknown hostname")
		assert.Empty(t, q.HostIDsFor(""), "entries without host")
	})

	t.Run("host ID to hostname", func(t *testing.T) {
		for _, tt := range []struct {
			id         hosts.ID
			hostname   string
			registered bool
		}{
			{id: "id-a", hostname: "edge-1", registered: true},
			{id: "id-d", registered: true},
			{id: "id-e", registered: true},
			{id: "edge-1"},
		} {
			hostname, registered := q.HostnameOf(tt.id)
			assert.Equal(t, tt.hostname, hostname, tt.id)
			assert.Equal(t, tt.registered, registered, tt.id)
		}
	})

	t.Run("callers cannot modify the index", func(t *testing.T) {
		ids := q.HostIDsFor("edge-1")
		ids[0] = "tampered"

		assert.Equal(t, hosts.Hosts{"id-a", "id-b"}, q.HostIDsFor("edge-1"))
	})
}

// TestQuery_EachHostIDQueried pins that entries are not compared by address or credential:
// a sensor registered under two host IDs is queried under each, and every result carries
// the host ID it was queried under
func TestQuery_EachHostIDQueried(t *testing.T) {
	// the sensor rejects every query, so that each result carries the host ID it was queried under
	var queries atomic.Int64
	sensor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		queries.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(sensor.Close)
	addr := sensor.Listener.Addr().String()

	for _, mode := range []struct {
		name      string
		keepAlive time.Duration
	}{{name: "plain"}, {name: "streaming", keepAlive: time.Second}} {
		t.Run(mode.name, func(t *testing.T) {
			queries.Store(0)

			q, err := New(writeConfig(t, strings.ReplaceAll("id-b: &b\n  addr: ADDR\nid-a: *b\n", "ADDR", addr)))
			require.NoError(t, err)

			resChan, _ := q.Query(t.Context(), hosts.Hosts{"id-a", "id-b", "unknown"}, &query.Args{KeepAlive: mode.keepAlive})
			var queried []string
			for res := range resChan {
				require.Error(t, res.Err())
				queried = append(queried, res.Hostname)
			}

			assert.ElementsMatch(t, []string{"id-a", "id-b", "unknown"}, queried)
			assert.GreaterOrEqual(t, queries.Load(), int64(2), "both host IDs reach the sensor")
		})
	}
}
