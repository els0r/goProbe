package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testKeyC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

func writeKeysFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "api-keys")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o400))
	return path
}

func TestAuthnConfig_LoadKeysFile(t *testing.T) {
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
			name:     "merged after keys, duplicates dropped",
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
			cfg := AuthnConfig{Keys: tt.keys}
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

func TestAuthnConfig_Validate(t *testing.T) {
	const demoKey = "da53ae3fb482db63d9606a9324a694bf51f7ad47623c04ab7b97a811f2a78e05"

	tests := []struct {
		name    string
		keys    []string
		invalid string // the key the error must not reveal; empty: valid
	}{
		{name: "no keys"},
		{name: "valid keys", keys: []string{testKeyA, testKeyB}},
		{name: "short key", keys: []string{testKeyA, "tooshort"}, invalid: "tooshort"},
		{name: "demo key", keys: []string{demoKey}, invalid: demoKey},
		{name: "blank key", keys: []string{testKeyA, strings.Repeat(" ", minKeyLength)}, invalid: strings.Repeat(" ", minKeyLength)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := AuthnConfig{Keys: tt.keys}.Validate()
			if tt.invalid == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.NotContains(t, err.Error(), tt.invalid, "the error must not reveal the key")
		})
	}
}

func TestAuthnConfig_LoadKeysFile_KeysAreValidated(t *testing.T) {
	cfg := AuthnConfig{KeysFile: writeKeysFile(t, "tooshort\n")}
	require.NoError(t, cfg.LoadKeysFile())

	err := cfg.Validate()
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "tooshort", "the error must not reveal the key")
}
