package apiclient

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/els0r/goProbe/v4/pkg/api/goprobe/client"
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
