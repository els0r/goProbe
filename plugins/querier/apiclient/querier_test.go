package apiclient

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func TestQuery_SameEndpoint_QueriedOnceUnderFirstRequestedHostID(t *testing.T) {
	// the sensor rejects every query, so that each result carries the host ID it was queried under
	sensor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(sensor.Close)
	addr := sensor.Listener.Addr().String()

	tests := []struct {
		name     string
		cfg      string
		hosts    hosts.Hosts
		expected []string
	}{
		{
			name:     "YAML alias",
			cfg:      "sensor-b: &b\n  addr: ADDR\nsensor-a: *b\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b"},
			expected: []string{"sensor-b"},
		},
		{
			name:     "identical entries",
			cfg:      "sensor-b: {addr: ADDR, key: k}\nsensor-a: {addr: ADDR, key: k}\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b"},
			expected: []string{"sensor-b"},
		},
		{
			name:     "entries differing in timeout and log",
			cfg:      "sensor-b: &b {addr: ADDR, timeout: 10s}\nsensor-a: {<<: *b, timeout: 5s, log: true}\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b"},
			expected: []string{"sensor-b"},
		},
		{
			name:     "only the second host ID",
			cfg:      "sensor-b: &b {addr: ADDR}\nsensor-a: *b\n",
			hosts:    hosts.Hosts{"sensor-a"},
			expected: []string{"sensor-a"},
		},
		{
			name:     "default and explicit scheme",
			cfg:      "sensor-b: {addr: ADDR}\nsensor-a: {addr: ADDR, scheme: http}\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b"},
			expected: []string{"sensor-b"},
		},
		{
			name:     "scheme spellings",
			cfg:      "sensor-b: {addr: ADDR, scheme: HTTP}\nsensor-a: {addr: ADDR, scheme: \"http://\"}\nsensor-c: {addr: \"http://ADDR\", scheme: https}\nsensor-d: {addr: ADDR/}\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b", "sensor-c", "sensor-d"},
			expected: []string{"sensor-b"},
		},
		{
			name:     "different schemes",
			cfg:      "sensor-b: {addr: ADDR}\nsensor-a: {addr: ADDR, scheme: https}\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b"},
			expected: []string{"sensor-a", "sensor-b"},
		},
		{
			name:     "token takes precedence over key",
			cfg:      "sensor-b: {addr: ADDR, token: t, key: k1}\nsensor-a: {addr: ADDR, token: t, key: k2}\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b"},
			expected: []string{"sensor-b"},
		},
		{
			name:     "host IDs from a merge at the root",
			cfg:      "<<: {sensor-b: {addr: ADDR}, sensor-a: {addr: ADDR}}\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b"},
			expected: []string{"sensor-a"},
		},
		{
			name:     "repeated and unknown host IDs",
			cfg:      "sensor-a: {addr: ADDR}\n",
			hosts:    hosts.Hosts{"sensor-a", "unknown", "sensor-a", "unknown"},
			expected: []string{"sensor-a", "unknown"},
		},
		{
			name:     "different addresses",
			cfg:      "sensor-b: &b {addr: ADDR}\nsensor-a: {<<: *b, addr: ADDR/prefix}\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b"},
			expected: []string{"sensor-a", "sensor-b"},
		},
		{
			name:     "different keys on one address",
			cfg:      "sensor-b: {addr: ADDR, key: k1}\nsensor-a: {addr: ADDR, key: k2}\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b"},
			expected: []string{"sensor-a", "sensor-b"},
		},
		{
			name:     "different tokens on one address",
			cfg:      "sensor-b: {addr: ADDR, token: t1}\nsensor-a: {addr: ADDR, token: t2}\n",
			hosts:    hosts.Hosts{"sensor-a", "sensor-b"},
			expected: []string{"sensor-a", "sensor-b"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "querier.yaml")
			require.NoError(t, os.WriteFile(path, []byte(strings.ReplaceAll(tt.cfg, "ADDR", addr)), 0o600))
			q, err := New(path)
			require.NoError(t, err)

			resChan, _ := q.Query(t.Context(), tt.hosts, &query.Args{KeepAlive: time.Second})
			var queried []string
			for res := range resChan {
				queried = append(queried, res.Hostname)
			}
			assert.ElementsMatch(t, tt.expected, queried)
		})
	}
}

func TestQuery_EndpointsSetInCode_QueriedOnce(t *testing.T) {
	sensor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(sensor.Close)
	addr := sensor.Listener.Addr().String()

	q := &APIClientQuerier{
		APIEndpoints: map[string]*client.Config{
			"sensor-a": {Addr: addr},
			"sensor-b": {Addr: addr, RequestTimeout: time.Second},
		},
		MaxConcurrent: 2,
	}

	resChan, _ := q.Query(t.Context(), hosts.Hosts{"sensor-b", "sensor-a"}, &query.Args{KeepAlive: time.Second})
	var queried []string
	for res := range resChan {
		queried = append(queried, res.Hostname)
	}
	assert.Equal(t, []string{"sensor-b"}, queried)
}
