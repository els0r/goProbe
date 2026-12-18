package client

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/els0r/goProbe/v4/pkg/api"
)

// Config specifies the configurable parts of the client
type Config struct {
	// Scheme is the URL scheme, http (the default) or https, normalized with
	// api.NormalizeScheme. A scheme carried by Addr takes precedence
	Scheme string `json:"scheme" yaml:"scheme"`
	Addr   string `json:"addr" yaml:"addr"`
	Key    string `json:"key,omitempty" yaml:"key,omitempty"`
	// KeyFile names a file holding the key. LoadKeyFile reads it into Key and clears KeyFile
	KeyFile string `json:"key_file,omitempty" yaml:"key_file,omitempty"`
	// Token is presented as a Bearer credential. It takes precedence over Key
	Token string `json:"token,omitempty" yaml:"token,omitempty"`

	RequestTimeout time.Duration `json:"timeout,omitempty" yaml:"timeout,omitempty"`

	Log bool `json:"log" yaml:"log"`
}

var (
	// ErrorEmptyAddress denotes that an empty config has been provided
	ErrorEmptyAddress = errors.New("no endpoint address (host:port) provided")

	// ErrKeyAndKeyFile denotes a config that sets both key and key_file
	ErrKeyAndKeyFile = errors.New("key and key_file are mutually exclusive")

	// ErrEmptyKeyFile denotes a key file that holds no key
	ErrEmptyKeyFile = errors.New("key file holds no key")

	// ErrMultilineKeyFile denotes a key file that holds more than one line, e.g. a key list
	ErrMultilineKeyFile = errors.New("key file holds more than one line")

	// ErrUnsupportedScheme denotes a scheme other than http or https
	ErrUnsupportedScheme = errors.New("unsupported scheme, use http or https")
)

// Validate validates the configuration
func (cfg *Config) Validate() error {
	if cfg.Addr == "" {
		return ErrorEmptyAddress
	}
	if cfg.Key != "" && cfg.KeyFile != "" {
		return ErrKeyAndKeyFile
	}
	switch api.NormalizeScheme(cfg.Scheme) {
	case "", api.SchemeHTTP, api.SchemeHTTPS:
		return nil
	}
	return fmt.Errorf("%w: %q", ErrUnsupportedScheme, cfg.Scheme)
}

// LoadKeyFile reads the key from KeyFile into Key and clears KeyFile, so that a loaded Config
// passes Validate and LoadKeyFile again. Without a KeyFile it does nothing. Setting both Key
// and KeyFile, a missing or unreadable file, or an empty one is an error
func (cfg *Config) LoadKeyFile() error {
	if cfg.KeyFile == "" {
		return nil
	}
	if cfg.Key != "" {
		return ErrKeyAndKeyFile
	}
	key, err := ReadKeyFile(cfg.KeyFile)
	if err != nil {
		return err
	}
	cfg.Key = key
	cfg.KeyFile = ""
	return nil
}

// ReadKeyFile returns the key held in the file at path, with surrounding whitespace trimmed.
// A file holding more than one line is an error
func ReadKeyFile(path string) (string, error) {
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return "", fmt.Errorf("failed to read key file: %w", err)
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return "", fmt.Errorf("%w: %s", ErrEmptyKeyFile, path)
	}
	if strings.ContainsAny(key, "\r\n") {
		return "", fmt.Errorf("%w: %s", ErrMultilineKeyFile, path)
	}
	return key, nil
}
