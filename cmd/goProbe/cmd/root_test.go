package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	gpconf "github.com/els0r/goProbe/v4/cmd/goProbe/config"
	"github.com/els0r/goProbe/v4/internal/logtest"
	"github.com/els0r/goProbe/v4/pkg/api"
	gpapi "github.com/els0r/goProbe/v4/pkg/api/goprobe"
	gpserver "github.com/els0r/goProbe/v4/pkg/api/goprobe/server"
	"github.com/els0r/goProbe/v4/pkg/conf"
	"github.com/els0r/telemetry/logging"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func TestNewRootCmd(t *testing.T) {
	tests := []struct {
		name            string
		args            []string
		configFile      string
		configContent   string
		expectedCfg     *gpconf.Config
		expectedCfgFile string
		expectError     bool
	}{
		{
			name: "all flags set",
			args: []string{
				"--db.path=/tmp/test/db",
				"--db.encoder_type=lz4",
				"--db.permissions=0755",
				"--autodetection.enabled=true",
				"--autodetection.exclude=lo,/docker.*/",
				"--syslog_flows=true",
				"--api.addr=127.0.0.1:8080",
				"--api.metrics=true",
				"--api.authn.keys=59436af63ebf98a39de763d56220edb90267debaa4180b864811c7a44ad35bc8",
				"--api.query_rate_limit.max_req_per_sec=10.5",
				"--api.query_rate_limit.max_burst=1",
				"--api.query_rate_limit.max_concurrent=1",
				"--local_buffers.size_limit=1048576",
				"--local_buffers.num_buffers=4",
			},
			expectedCfg: &gpconf.Config{
				DB: gpconf.DBConfig{
					Path:        "/tmp/test/db",
					EncoderType: "lz4",
					Permissions: 0755,
				},
				AutoDetection: gpconf.AutoDetectionConfig{
					Enabled: true,
					Exclude: []string{"lo", "/docker.*/"},
				},
				SyslogFlows: true,
				API: gpconf.APIConfig{
					Addr:                "127.0.0.1:8080",
					Metrics:             true,
					DisableIfaceMetrics: false,
					Profiling:           false,
					Timeout:             0,
					Authn:               api.AuthnConfig{Keys: []string{"59436af63ebf98a39de763d56220edb90267debaa4180b864811c7a44ad35bc8"}},
					QueryRateLimit: gpconf.QueryRateLimitConfig{
						MaxReqPerSecond: rate.Limit(10.5),
						MaxBurst:        1,
						MaxConcurrent:   1,
					},
				},
				LocalBuffers: gpconf.LocalBufferConfig{
					SizeLimit:  1048576,
					NumBuffers: 4,
				},
				Interfaces: make(gpconf.Ifaces),
			},
			expectedCfgFile: "",
			expectError:     false,
		},
		{
			name: "basic invocation (db path + autodetection)",
			args: []string{
				"--db.path=/var/lib/goprobe/db",
				"--autodetection.enabled=true",
			},
			expectedCfg: &gpconf.Config{
				DB: gpconf.DBConfig{
					Path:        "/var/lib/goprobe/db",
					EncoderType: "lz4",
				},
				AutoDetection: gpconf.AutoDetectionConfig{
					Enabled: true,
					Exclude: []string{},
				},
				API: gpconf.APIConfig{
					Authn: api.AuthnConfig{Keys: []string{}},
				},
			},
			expectedCfgFile: "",
			expectError:     false,
		},
		{
			name: "missing mandatory db path",
			args: []string{
				"--autodetection.enabled=true",
			},
			expectError: true,
		},
		{
			name:       "config file flag",
			args:       []string{},
			configFile: "test-config.yaml",
			configContent: `---
db:
  path: /test/db/path
  encoder_type: lz4
  permissions: 0750
syslog_flows: true
api:
  addr: 192.168.1.1:8888
  metrics: true
interfaces:
  eth0:
    promisc: true
    ring_buffer:
      num_blocks: 8
      block_size: 2048
`,
			expectedCfg: &gpconf.Config{
				DB: gpconf.DBConfig{
					Path:        "/test/db/path",
					EncoderType: "lz4",
					Permissions: 0750,
				},
				AutoDetection: gpconf.AutoDetectionConfig{
					Enabled: false,
					Exclude: []string{},
				},
				SyslogFlows: true,
				API: gpconf.APIConfig{
					Addr:                "192.168.1.1:8888",
					Metrics:             true,
					DisableIfaceMetrics: false,
					Profiling:           false,
					Timeout:             0,
					Authn:               api.AuthnConfig{Keys: []string{}},
					QueryRateLimit: gpconf.QueryRateLimitConfig{
						MaxReqPerSecond: 0,
						MaxBurst:        0,
						MaxConcurrent:   0,
					},
				},
				Interfaces: gpconf.Ifaces{
					"eth0": gpconf.CaptureConfig{
						Promisc: true,
						RingBuffer: &gpconf.RingBufferConfig{
							NumBlocks: 8,
							BlockSize: 2048,
						},
					},
				},
			},
			expectedCfgFile: "",
			expectError:     false,
		},
		{
			name:       "config file preserves dotted interface names",
			args:       []string{},
			configFile: "test-config.yaml",
			configContent: `---
db:
  path: /tmp/db
api:
  addr: 127.0.0.1:11081
  disable_iface_metrics: true
  metrics: true
  profiling: true
interfaces:
  eth0:
    promisc: true
    ring_buffer: &ring_buffer
      block_size: 1048576
      num_blocks: 4
  eth40.1:
    ring_buffer: *ring_buffer
  eth40.6:
    ring_buffer: *ring_buffer
`,
			expectedCfg: &gpconf.Config{
				DB: gpconf.DBConfig{
					Path:        "/tmp/db",
					EncoderType: "lz4",
				},
				AutoDetection: gpconf.AutoDetectionConfig{
					Enabled: false,
					Exclude: []string{},
				},
				API: gpconf.APIConfig{
					Addr:                "127.0.0.1:11081",
					Metrics:             true,
					DisableIfaceMetrics: true,
					Profiling:           true,
					Authn:               api.AuthnConfig{Keys: []string{}},
				},
				Interfaces: gpconf.Ifaces{
					"eth0": {
						Promisc: true,
						RingBuffer: &gpconf.RingBufferConfig{
							BlockSize: 1048576,
							NumBlocks: 4,
						},
					},
					"eth40.1": {
						RingBuffer: &gpconf.RingBufferConfig{
							BlockSize: 1048576,
							NumBlocks: 4,
						},
					},
					"eth40.6": {
						RingBuffer: &gpconf.RingBufferConfig{
							BlockSize: 1048576,
							NumBlocks: 4,
						},
					},
				},
			},
			expectedCfgFile: "",
			expectError:     false,
		},
		{
			name:       "config file can be completed by db path flag override",
			args:       []string{"--db.path=/override/db"},
			configFile: "test-config.yaml",
			configContent: `---
interfaces:
  eth40.1:
    ring_buffer:
      block_size: 1048576
      num_blocks: 4
`,
			expectedCfg: &gpconf.Config{
				DB: gpconf.DBConfig{
					Path:        "/override/db",
					EncoderType: "lz4",
				},
				AutoDetection: gpconf.AutoDetectionConfig{
					Enabled: false,
					Exclude: []string{},
				},
				API: gpconf.APIConfig{
					Authn: api.AuthnConfig{Keys: []string{}},
				},
				Interfaces: gpconf.Ifaces{
					"eth40.1": {
						RingBuffer: &gpconf.RingBufferConfig{
							BlockSize: 1048576,
							NumBlocks: 4,
						},
					},
				},
			},
			expectedCfgFile: "",
			expectError:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Reset viper for each test
			viper.Reset()

			// Setup test config file if needed
			var tempDir string
			var configPath string
			if tt.configFile != "" {
				var err error
				tempDir, err = os.MkdirTemp("", "goprobe-test-*")
				require.NoError(t, err)
				t.Cleanup(func() {
					require.Nil(t, os.RemoveAll(tempDir))
				})

				configPath = filepath.Join(tempDir, tt.configFile)
				err = os.WriteFile(configPath, []byte(tt.configContent), 0600)
				require.NoError(t, err)

				// Add config flag to args
				tt.args = append([]string{"--config=" + configPath}, tt.args...)
			}

			// Track if runFunc was called and capture config values
			var capturedCfg *gpconf.Config
			runFuncCalled := false

			testRunFunc := func(_ context.Context, cfg *gpconf.Config) error {
				runFuncCalled = true
				capturedCfg = cfg
				return nil
			}

			// Create root command
			rootCmd, err := newRootCmd(testRunFunc)
			require.NoError(t, err)
			require.NotNil(t, rootCmd)

			// Set args and execute
			rootCmd.SetArgs(tt.args)
			err = rootCmd.Execute()

			if tt.expectError {
				assert.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.True(t, runFuncCalled, "runFunc should have been called")

			// Verify config values
			require.NotNil(t, capturedCfg)

			// DB config
			assert.Equal(t, tt.expectedCfg.DB.Path, capturedCfg.DB.Path, "DB.Path mismatch")
			assert.Equal(t, tt.expectedCfg.DB.EncoderType, capturedCfg.DB.EncoderType, "DB.EncoderType mismatch")
			assert.Equal(t, tt.expectedCfg.DB.Permissions, capturedCfg.DB.Permissions, "DB.Permissions mismatch")

			// AutoDetection config
			assert.Equal(t, tt.expectedCfg.AutoDetection.Enabled, capturedCfg.AutoDetection.Enabled, "AutoDetection.Enabled mismatch")
			assert.Equal(t, tt.expectedCfg.AutoDetection.Exclude, capturedCfg.AutoDetection.Exclude, "AutoDetection.Exclude mismatch")

			// SyslogFlows
			assert.Equal(t, tt.expectedCfg.SyslogFlows, capturedCfg.SyslogFlows, "SyslogFlows mismatch")

			// API config
			require.NotNil(t, capturedCfg.API, "API should not be nil")
			assert.EqualValues(t, tt.expectedCfg.API, capturedCfg.API, "API config mismatch")

			// LocalBuffers config
			require.NotNil(t, capturedCfg.LocalBuffers, "LocalBuffers should not be nil")
			assert.Equal(t, tt.expectedCfg.LocalBuffers.SizeLimit, capturedCfg.LocalBuffers.SizeLimit, "LocalBuffers.SizeLimit mismatch")
			assert.Equal(t, tt.expectedCfg.LocalBuffers.NumBuffers, capturedCfg.LocalBuffers.NumBuffers, "LocalBuffers.NumBuffers mismatch")

			// Interfaces
			assert.NotNil(t, capturedCfg.Interfaces, "Interfaces should not be nil")
			if tt.expectedCfg.Interfaces != nil {
				assert.Equal(t, len(tt.expectedCfg.Interfaces), len(capturedCfg.Interfaces), "Interfaces length mismatch")
				for ifaceName, expectedIface := range tt.expectedCfg.Interfaces {
					actualIface, exists := capturedCfg.Interfaces[ifaceName]
					assert.True(t, exists, "Interface %s should exist", ifaceName)
					assert.Equal(t, expectedIface, actualIface, "Interface %s config mismatch", ifaceName)
				}
			}
			assert.NotContains(t, capturedCfg.Interfaces, "eth40", "Physical parent interface should not be synthesized from dotted interface names")
		})
	}
}

func TestLoadConfigReloadPreservesFlagOverrides(t *testing.T) {
	viper.Reset()

	tempDir, err := os.MkdirTemp("", "goprobe-reload-test-*")
	require.NoError(t, err)
	t.Cleanup(func() {
		require.Nil(t, os.RemoveAll(tempDir))
	})

	configPath := filepath.Join(tempDir, "test-config.yaml")
	configContent := `---
interfaces:
  eth40.1:
    ring_buffer:
      block_size: 1048576
      num_blocks: 4
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0600))

	rootCmd, err := newRootCmd(func(_ context.Context, _ *gpconf.Config) error { return nil })
	require.NoError(t, err)
	rootCmd.SetArgs([]string{"--config=" + configPath, "--db.path=/override/db"})
	require.NoError(t, rootCmd.ParseFlags([]string{"--config=" + configPath, "--db.path=/override/db"}))
	viper.Set(conf.ConfigFile, configPath)

	cfg, err := loadConfig()
	require.NoError(t, err)
	require.Equal(t, "/override/db", cfg.DB.Path)
	require.Contains(t, cfg.Interfaces, "eth40.1")
	require.NotContains(t, cfg.Interfaces, "eth40")

	monitor, err := newConfigMonitor(cfg)
	require.NoError(t, err)

	_, _, _, err = monitor.Reload(context.Background(), nil)
	require.NoError(t, err)

	reloaded := monitor.GetConfig()
	require.NotNil(t, reloaded)
	assert.Equal(t, "/override/db", reloaded.DB.Path)
	assert.Contains(t, reloaded.Interfaces, "eth40.1")
	assert.NotContains(t, reloaded.Interfaces, "eth40")
}

func TestInitConfigKeysFile(t *testing.T) {
	const (
		fileKey   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		envKey    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		cfgKey    = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
		envKeyArg = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	)

	tempDir := t.TempDir()
	keysFile := filepath.Join(tempDir, "api-keys")
	require.NoError(t, os.WriteFile(keysFile, []byte("# from the config file\n"+fileKey+"\n"), 0o400))
	envKeysFile := filepath.Join(tempDir, "api-keys-env")
	require.NoError(t, os.WriteFile(envKeysFile, []byte(envKey+"\n"), 0o400))

	tests := []struct {
		name     string
		keysFile string            // api.authn.keys_file in the config file
		env      map[string]string // environment
		flag     string            // --api.authn.keys_file
		expected []string
		err      bool
	}{
		{name: "keys_file merged with keys", keysFile: keysFile, expected: []string{cfgKey, fileKey}},
		{name: "env overrides keys_file", keysFile: keysFile, env: map[string]string{"API_AUTHN_KEYS_FILE": envKeysFile}, expected: []string{cfgKey, envKey}},
		{name: "env without keys_file", env: map[string]string{"API_AUTHN_KEYS_FILE": envKeysFile}, expected: []string{cfgKey, envKey}},
		{name: "env keys override keys", keysFile: keysFile, env: map[string]string{"API_AUTHN_KEYS": envKeyArg}, expected: []string{envKeyArg, fileKey}},
		{name: "flag without keys_file", flag: envKeysFile, expected: []string{cfgKey, envKey}},
		{name: "missing keys_file", keysFile: filepath.Join(tempDir, "missing"), err: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()

			configPath := filepath.Join(t.TempDir(), "goprobe.yaml")
			configContent := "db:\n  path: /tmp/db\napi:\n  addr: localhost:8145\n  authn:\n    keys:\n      - " + cfgKey + "\n"
			if tt.keysFile != "" {
				configContent += "    keys_file: " + tt.keysFile + "\n"
			}
			require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0o600))
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			rootCmd, err := newRootCmd(func(_ context.Context, _ *gpconf.Config) error { return nil })
			require.NoError(t, err)
			args := []string{"--config=" + configPath}
			if tt.flag != "" {
				args = append(args, "--"+flagAPIAuthnKeysFile+"="+tt.flag)
			}
			require.NoError(t, rootCmd.ParseFlags(args))
			viper.Set(conf.ConfigFile, configPath)

			cfg := &gpconf.Config{}
			err = initConfig(cfg)
			if tt.err {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, cfg.API.Authn.Keys)
		})
	}
}

func TestLoadConfigSucceedsAfterKeysFileRemoved(t *testing.T) {
	const fileKey = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	viper.Reset()

	tempDir := t.TempDir()
	keysFile := filepath.Join(tempDir, "api-keys")
	require.NoError(t, os.WriteFile(keysFile, []byte(fileKey+"\n"), 0o600))

	configPath := filepath.Join(tempDir, "goprobe.yaml")
	configContent := "db:\n  path: /tmp/db\napi:\n  addr: localhost:8145\n  authn:\n    keys_file: " + keysFile + "\n" +
		"interfaces:\n  eth0:\n    ring_buffer:\n      block_size: 1048576\n      num_blocks: 4\n"
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0o600))

	rootCmd, err := newRootCmd(func(_ context.Context, _ *gpconf.Config) error { return nil })
	require.NoError(t, err)
	require.NoError(t, rootCmd.ParseFlags([]string{"--config=" + configPath}))
	viper.Set(conf.ConfigFile, configPath)

	cfg := &gpconf.Config{}
	require.NoError(t, initConfig(cfg))
	require.Equal(t, []string{fileKey}, cfg.API.Authn.Keys)

	require.NoError(t, os.Remove(keysFile))

	reloaded, err := loadConfig()
	require.NoError(t, err)
	assert.Contains(t, reloaded.Interfaces, "eth0")
	assert.Equal(t, keysFile, reloaded.API.Authn.KeysFile)

	monitor, err := newConfigMonitor(cfg)
	require.NoError(t, err)
	_, _, _, err = monitor.Reload(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, []string{fileKey}, cfg.API.Authn.Keys, "startup keys must not change on reload")
}

// TestStartupConfigSnapshot pins that the startup takes every setting from the configuration
// PreRunE read and checked. Right after PreRunE, the config file is swapped for one with
// another listener and interface, no keys and profiling on: neither the monitor nor the API
// server may pick it up
func TestStartupConfigSnapshot(t *testing.T) {
	const (
		cliKey     = "59436af63ebf98a39de763d56220edb90267debaa4180b864811c7a44ad35bc8"
		fileKey    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		ringBuffer = "    ring_buffer:\n      block_size: 1048576\n      num_blocks: 4\n"
	)

	viper.Reset()

	tempDir := t.TempDir()
	keysFile := filepath.Join(tempDir, "api-keys")
	require.NoError(t, os.WriteFile(keysFile, []byte(fileKey+"\n"), 0o600))

	listenerA := "unix:" + filepath.Join(tempDir, "a.sock")
	configA := "db:\n  path: /tmp/db\napi:\n  addr: " + listenerA + "\n  authn:\n    keys_file: " + keysFile + "\n" +
		"interfaces:\n  eth0:\n" + ringBuffer
	// checked by PreRunE, configB would reject the key passed on the command line
	configB := "db:\n  path: /tmp/db\napi:\n  addr: unix:" + filepath.Join(tempDir, "b.sock") + "\n  profiling: true\n" +
		"interfaces:\n  eth1:\n" + ringBuffer
	configPath := filepath.Join(tempDir, "goprobe.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte(configA), 0o600))

	var (
		startupCfg *gpconf.Config
		monitor    *gpconf.Monitor
		apiServer  *gpserver.Server
	)
	rootCmd, err := newRootCmd(func(ctx context.Context, cfg *gpconf.Config) error {
		if err := os.WriteFile(configPath, []byte(configB), 0o600); err != nil {
			return err
		}

		// build the monitor and the API server the way run does
		m, err := newConfigMonitor(cfg)
		if err != nil {
			return err
		}
		startupCfg, monitor, apiServer = cfg, m, newAPIServer(ctx, cfg, nil, m, nil)
		return nil
	})
	require.NoError(t, err)
	rootCmd.SetArgs([]string{"--config=" + configPath, "--" + flagAPIAuthnKeys + "=" + cliKey})
	require.NoError(t, rootCmd.Execute(), "PreRunE must check the key flag against configA, which has profiling off")

	// the monitor, whose reloads update the capture, starts from the checked configuration
	require.Same(t, startupCfg, monitor.GetConfig())
	assert.Contains(t, monitor.GetConfig().Interfaces, "eth0")
	assert.NotContains(t, monitor.GetConfig().Interfaces, "eth1")

	// the API server listens where configA says, requires its keys and serves no profiling
	assert.Equal(t, listenerA, startupCfg.API.Addr)
	assert.False(t, startupCfg.API.Profiling)
	assert.Equal(t, []string{cliKey, fileKey}, startupCfg.API.Authn.Keys)
	for _, tt := range []struct {
		path     string
		expected int
	}{
		{path: gpapi.StatusRoute, expected: http.StatusUnauthorized},
		{path: "/debug/pprof/cmdline", expected: http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		apiServer.API().Adapter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
		assert.Equal(t, tt.expected, rec.Code, tt.path)
	}
}

func TestKeysFlagWithProfiling(t *testing.T) {
	const key = "59436af63ebf98a39de763d56220edb90267debaa4180b864811c7a44ad35bc8"

	keysFile := filepath.Join(t.TempDir(), "api-keys")
	require.NoError(t, os.WriteFile(keysFile, []byte(key+"\n"), 0o600))

	tests := []struct {
		name      string
		args      []string
		cfgAPI    string // api section of the config file
		env       map[string]string
		profiling bool
		expectErr error
	}{
		{
			name:      "keys flag with profiling flag",
			args:      []string{"--api.authn.keys=" + key, "--api.profiling=true"},
			expectErr: errKeysFlagWithProfiling,
		},
		{
			name:      "keys flag with profiling from config file",
			args:      []string{"--api.authn.keys=" + key},
			cfgAPI:    "  profiling: true\n",
			expectErr: errKeysFlagWithProfiling,
		},
		{
			name: "keys flag without profiling",
			args: []string{"--api.authn.keys=" + key},
		},
		{
			name:      "keys from env with profiling",
			args:      []string{"--api.profiling=true"},
			env:       map[string]string{envAPIAuthnKeys: key},
			profiling: true,
		},
		{
			name:      "keys from config file with profiling",
			args:      []string{"--api.profiling=true"},
			cfgAPI:    "  authn:\n    keys:\n      - " + key + "\n",
			profiling: true,
		},
		{
			name:      "keys file flag with profiling",
			args:      []string{"--api.profiling=true", "--api.authn.keys_file=" + keysFile},
			profiling: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			configPath := filepath.Join(t.TempDir(), "goprobe.yaml")
			configContent := "db:\n  path: /tmp/db\nautodetection:\n  enabled: true\napi:\n  addr: localhost:8145\n" + tt.cfgAPI
			require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0o600))

			var capturedCfg *gpconf.Config
			rootCmd, err := newRootCmd(func(_ context.Context, cfg *gpconf.Config) error {
				capturedCfg = cfg
				return nil
			})
			require.NoError(t, err)
			rootCmd.SetArgs(append([]string{"--config=" + configPath}, tt.args...))

			err = rootCmd.Execute()
			if tt.expectErr != nil {
				require.ErrorIs(t, err, tt.expectErr)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, capturedCfg)
			assert.Equal(t, tt.profiling, capturedCfg.API.Profiling)
			assert.Equal(t, []string{key}, capturedCfg.API.Authn.Keys)
		})
	}
}

// legacyKeysRecord is the structured view of a log line warning about legacy key settings
type legacyKeysRecord struct {
	Level    string   `json:"level"`
	Msg      string   `json:"msg"`
	Settings []string `json:"settings"`
}

// TestLegacyKeys pins that the key settings under api.keys / api.keys_file are ignored: a
// warning names each one that is set, the keys file is not read and no key is required
func TestLegacyKeys(t *testing.T) {
	const key = "59436af63ebf98a39de763d56220edb90267debaa4180b864811c7a44ad35bc8"

	missingFile := filepath.Join(t.TempDir(), "missing")

	tests := []struct {
		name     string
		cfgAPI   string // api section of the config file
		env      map[string]string
		args     []string // extra command line arguments
		expected []string // legacy settings named by the warning; nil: no warning
		keys     []string // resulting authn keys
	}{
		{name: "none"},
		{name: "authn keys", cfgAPI: "  authn:\n    keys:\n      - " + key + "\n", keys: []string{key}},
		{name: "keys in config file", cfgAPI: "  keys:\n    - " + key + "\n", expected: []string{"api.keys"}},
		{name: "keys_file in config file", cfgAPI: "  keys_file: " + missingFile + "\n", expected: []string{"api.keys_file"}},
		{name: "API_KEYS", env: map[string]string{"API_KEYS": key}, expected: []string{"api.keys"}},
		{name: "API_KEYS_FILE", env: map[string]string{"API_KEYS_FILE": missingFile}, expected: []string{"api.keys_file"}},
		{name: "--api.keys flag", args: []string{"--api.keys=" + key}, expected: []string{"api.keys"}},
		{
			name:     "legacy keys next to authn keys",
			cfgAPI:   "  keys:\n    - " + key + "\n  authn:\n    keys:\n      - " + key + "\n",
			expected: []string{"api.keys"},
			keys:     []string{key},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			configPath := filepath.Join(t.TempDir(), "goprobe.yaml")
			configContent := "db:\n  path: /tmp/db\napi:\n  addr: localhost:8145\n" + tt.cfgAPI
			require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0o600))

			rootCmd, err := newRootCmd(func(_ context.Context, _ *gpconf.Config) error { return nil })
			require.NoError(t, err)
			require.NoError(t, rootCmd.ParseFlags(append([]string{"--config=" + configPath}, tt.args...)))
			viper.Set(conf.ConfigFile, configPath)

			cfg := &gpconf.Config{}
			require.NoError(t, initConfig(cfg))
			if tt.keys == nil {
				assert.Empty(t, cfg.API.Authn.Keys)
			} else {
				assert.Equal(t, tt.keys, cfg.API.Authn.Keys)
			}

			records := logtest.Capture[legacyKeysRecord](t, logging.LevelDebug)
			warnLegacyKeys()

			var warned []string
			for _, rec := range records() {
				if rec.Level == "warn" && rec.Msg == msgLegacyKeys {
					warned = append(warned, rec.Settings...)
				}
			}
			assert.Equal(t, tt.expected, warned)
		})
	}
}
