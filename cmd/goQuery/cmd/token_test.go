package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/els0r/goProbe/v4/cmd/goQuery/pkg/conf"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQueryServerToken(t *testing.T) {
	writeFile := func(t *testing.T, name, content string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}

	tests := []struct {
		name        string
		configToken string // query.server.token in a config file read by viper
		env         string // QUERY_SERVER_TOKEN
		tokenFile   func(t *testing.T) string
		expected    string
		expectErr   string
	}{
		{name: "no credential", expected: ""},
		{name: "config", configToken: "from-config", expected: "from-config"},
		{name: "environment", env: "from-env", expected: "from-env"},
		{
			name:      "file with trailing newline",
			tokenFile: func(t *testing.T) string { return writeFile(t, "token", "from-file\n") },
			expected:  "from-file",
		},
		{
			name:      "empty file",
			tokenFile: func(t *testing.T) string { return writeFile(t, "token", " \n") },
			expectErr: "is empty",
		},
		{
			name:      "file at the size limit",
			tokenFile: func(t *testing.T) string { return writeFile(t, "token", strings.Repeat("a", maxTokenFileBytes)) },
			expected:  strings.Repeat("a", maxTokenFileBytes),
		},
		{
			name:      "oversized file",
			tokenFile: func(t *testing.T) string { return writeFile(t, "token", strings.Repeat("a", maxTokenFileBytes+1)) },
			expectErr: "exceeds 65536 bytes",
		},
		{
			name:      "missing file",
			tokenFile: func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent") },
			expectErr: "failed to read",
		},
		{
			name:        "config and file are ambiguous",
			configToken: "from-config",
			tokenFile:   func(t *testing.T) string { return writeFile(t, "token", "from-file") },
			expectErr:   "got query.server.token-file, query.server.token",
		},
		{
			name:        "config and environment are ambiguous",
			configToken: "from-config",
			env:         "from-env",
			expectErr:   "got query.server.token, QUERY_SERVER_TOKEN",
		},
		{
			name:      "environment and file are ambiguous",
			env:       "from-env",
			tokenFile: func(t *testing.T) string { return writeFile(t, "token", "from-file") },
			expectErr: "got query.server.token-file, QUERY_SERVER_TOKEN",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Setenv(queryServerTokenEnv, tt.env)

			config := "query:\n  server:\n    addr: unix:/run/global-query.sock\n"
			if tt.configToken != "" {
				config += "    token: " + tt.configToken + "\n"
			}
			viper.SetConfigFile(writeFile(t, "goquery.yaml", config))
			require.NoError(t, viper.ReadInConfig())

			if tt.tokenFile != nil {
				viper.Set(conf.QueryServerTokenFile, tt.tokenFile(t))
			}

			token, err := queryServerToken()
			if tt.expectErr != "" {
				require.ErrorContains(t, err, tt.expectErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, token)
		})
	}
}
