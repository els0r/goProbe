package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testKeyA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testKeyB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testKeyC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

func writeKeysFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "api-keys")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o400))
	return path
}

func TestAPIConfig_LoadKeysFile(t *testing.T) {
	tests := []struct {
		name     string
		keys     []string
		content  *string // nil: no file at the path
		noFile   bool    // no keys_file configured
		expected []string
		err      error
	}{
		{name: "no keys file", noFile: true, keys: []string{testKeyA}, expected: []string{testKeyA}},
		{name: "one key", content: new(testKeyA + "\n"), expected: []string{testKeyA}},
		{name: "no trailing newline", content: new(testKeyA), expected: []string{testKeyA}},
		{
			name:     "comments, blanks and whitespace",
			content:  new("# stable\n" + testKeyA + "\n\n   \n  # pre-prod\n\t" + testKeyB + "  \r\n"),
			expected: []string{testKeyA, testKeyB},
		},
		{
			name:     "merged after api.keys, duplicates dropped",
			keys:     []string{testKeyA, testKeyC},
			content:  new(testKeyB + "\n" + testKeyA + "\n" + testKeyB + "\n"),
			expected: []string{testKeyA, testKeyC, testKeyB},
		},
		{name: "empty file", content: new(""), err: ErrNoKeysInFile},
		{name: "comments only", content: new("# no keys yet\n\n"), keys: []string{testKeyA}, err: ErrNoKeysInFile},
		{name: "missing file", err: os.ErrNotExist},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := APIConfig{Keys: tt.keys}
			switch {
			case tt.noFile:
			case tt.content == nil:
				cfg.KeysFile = filepath.Join(t.TempDir(), "missing")
			default:
				cfg.KeysFile = writeKeysFile(t, *tt.content)
			}

			err := cfg.LoadKeysFile()
			if tt.err != nil {
				require.ErrorIs(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, cfg.Keys)
		})
	}
}

func TestAPIConfig_LoadKeysFile_KeysAreValidated(t *testing.T) {
	cfg := APIConfig{Addr: "localhost:8145", KeysFile: writeKeysFile(t, "tooshort\n")}
	require.NoError(t, cfg.LoadKeysFile())

	err := cfg.validate()
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "tooshort", "the error must not reveal the key")
}
