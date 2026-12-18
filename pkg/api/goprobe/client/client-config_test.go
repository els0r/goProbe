package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func writeKeyFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "client.key")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o400))
	return path
}

func TestConfig_LoadKeyFile(t *testing.T) {
	tests := []struct {
		name     string
		cfg      func(t *testing.T) Config
		expected string
		err      error
	}{
		{
			name:     "no key file keeps key",
			cfg:      func(*testing.T) Config { return Config{Key: testKey} },
			expected: testKey,
		},
		{
			name:     "fills key",
			cfg:      func(t *testing.T) Config { return Config{KeyFile: writeKeyFile(t, testKey)} },
			expected: testKey,
		},
		{
			name:     "trims surrounding whitespace",
			cfg:      func(t *testing.T) Config { return Config{KeyFile: writeKeyFile(t, "\n  "+testKey+" \r\n")} },
			expected: testKey,
		},
		{
			name: "conflicts with key",
			cfg: func(t *testing.T) Config {
				return Config{Key: testKey, KeyFile: writeKeyFile(t, testKey)}
			},
			err: ErrKeyAndKeyFile,
		},
		{
			name: "missing file",
			cfg: func(t *testing.T) Config {
				return Config{KeyFile: filepath.Join(t.TempDir(), "missing")}
			},
			err: os.ErrNotExist,
		},
		{
			name: "empty file",
			cfg:  func(t *testing.T) Config { return Config{KeyFile: writeKeyFile(t, " \n")} },
			err:  ErrEmptyKeyFile,
		},
		{
			name: "multiline key file",
			cfg:  func(t *testing.T) Config { return Config{KeyFile: writeKeyFile(t, testKey+"\n"+testKey+"\n")} },
			err:  ErrMultilineKeyFile,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg(t)
			err := cfg.LoadKeyFile()
			if tt.err != nil {
				require.ErrorIs(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, cfg.Key)
			assert.Empty(t, cfg.KeyFile, "a loaded key file is cleared")
		})
	}
}

func TestConfig_Validate_Scheme(t *testing.T) {
	tests := []struct {
		name   string
		scheme string
		err    error
	}{
		{name: "default", scheme: ""},
		{name: "http", scheme: "http"},
		{name: "https", scheme: "https"},
		{name: "https with separator", scheme: "https://"},
		{name: "upper case", scheme: "HTTPS"},
		{name: "ftp", scheme: "ftp", err: ErrUnsupportedScheme},
		{name: "httpss", scheme: "httpss", err: ErrUnsupportedScheme},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{Addr: "sensor:8145", Scheme: tt.scheme}
			err := cfg.Validate()
			if tt.err != nil {
				require.ErrorIs(t, err, tt.err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestConfig_LoadKeyFile_LoadedConfigStaysValid(t *testing.T) {
	tests := []struct {
		name  string
		check func(cfg *Config) error
	}{
		{name: "Validate", check: (*Config).Validate},
		{name: "second LoadKeyFile", check: (*Config).LoadKeyFile},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{Addr: "localhost:8145", KeyFile: writeKeyFile(t, testKey)}
			require.NoError(t, cfg.LoadKeyFile())

			require.NoError(t, tt.check(&cfg))
			assert.Equal(t, testKey, cfg.Key)
			assert.Empty(t, cfg.KeyFile)
		})
	}
}

func TestNewFromReader_KeyFile(t *testing.T) {
	path := writeKeyFile(t, testKey+"\n")

	tests := []struct {
		name     string
		yaml     string
		expected string
		err      error
	}{
		{name: "key_file fills key", yaml: "addr: localhost:8145\nkey_file: " + path + "\n", expected: testKey},
		{name: "key and key_file", yaml: "addr: localhost:8145\nkey: " + testKey + "\nkey_file: " + path + "\n", err: ErrKeyAndKeyFile},
		{name: "missing key_file", yaml: "addr: localhost:8145\nkey_file: " + path + ".missing\n", err: os.ErrNotExist},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := NewFromReader(strings.NewReader(tt.yaml))
			if tt.err != nil {
				require.ErrorIs(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, c)
		})
	}
}
