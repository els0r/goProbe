package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrNoKeysInFile denotes a keys file without a single key
var ErrNoKeysInFile = errors.New("no API keys in keys file")

// LoadKeysFile merges the keys from KeysFile into Keys, dropping duplicates. Without a
// KeysFile it does nothing. A missing or unreadable file, or one without a key, is an error
func (a *APIConfig) LoadKeysFile() error {
	if a.KeysFile == "" {
		return nil
	}
	keys, err := ReadKeysFile(a.KeysFile)
	if err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(a.Keys)+len(keys))
	merged := make([]string, 0, len(a.Keys)+len(keys))
	for _, key := range slices.Concat(a.Keys, keys) {
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		merged = append(merged, key)
	}
	a.Keys = merged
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
