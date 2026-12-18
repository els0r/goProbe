package api

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// minKeyLength is the minimum length of an API key (e.g. a hex-encoded SHA-256)
const minKeyLength = 32

// ErrNoKeysInFile denotes a keys file without a single key
var ErrNoKeysInFile = errors.New("no API keys in keys file")

// demoKeys are the API keys shown in the README files. They are rejected as compromised
var demoKeys = map[string]struct{}{
	"da53ae3fb482db63d9606a9324a694bf51f7ad47623c04ab7b97a811f2a78e05": {},
	"9e3b84ae1437a73154ac5c48a37d5085a3f6e68621b56b626f81620de271a2f6": {},
}

// AuthnConfig configures the API keys an API server requires. Without keys, authentication
// is off
type AuthnConfig struct {
	// Keys are the API keys a request for a secured operation may present
	Keys []string `json:"keys" yaml:"keys" mapstructure:"keys"`
	// KeysFile names a file with one API key per line. LoadKeysFile merges its keys into Keys
	KeysFile string `json:"keys_file" yaml:"keys_file" mapstructure:"keys_file"`
}

// LoadKeysFile merges the keys from KeysFile into Keys, dropping duplicates. Without a
// KeysFile it does nothing. A missing or unreadable file, or one without a key, is an error
func (c *AuthnConfig) LoadKeysFile() error {
	if c.KeysFile == "" {
		return nil
	}
	keys, err := ReadKeysFile(c.KeysFile)
	if err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(c.Keys)+len(keys))
	merged := make([]string, 0, len(c.Keys)+len(keys))
	for _, key := range slices.Concat(c.Keys, keys) {
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		merged = append(merged, key)
	}
	c.Keys = merged
	return nil
}

// Validate rejects blank, short and demo keys. Its errors never contain a key
func (c AuthnConfig) Validate() error {
	for _, key := range c.Keys {
		if err := checkKey(key); err != nil {
			return err
		}
	}
	return nil
}

func checkKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("API key considered insecure: blank key")
	}
	if len(key) < minKeyLength {
		return fmt.Errorf("API key considered insecure: insufficient key length %d", len(key))
	}
	if _, demo := demoKeys[key]; demo {
		return errors.New("API key considered compromised: identical to demo-key in README.md")
	}
	return nil
}

// ReadKeysFile reads API keys from path: one key per line, surrounding whitespace trimmed.
// Blank lines and lines starting with # are skipped
func ReadKeysFile(path string) ([]string, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("failed to open keys file: %w", err)
	}
	defer func() { _ = f.Close() }()

	var keys []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		keys = append(keys, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed to read keys file %s: %w", path, err)
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNoKeysInFile, path)
	}
	return keys, nil
}
