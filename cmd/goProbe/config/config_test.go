package config

import (
	"sort"
	"strings"
	"testing"

	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/defaults"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIConfig_Validate_AuthnKeys(t *testing.T) {
	const validKey = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	tests := []struct {
		name    string
		cfg     APIConfig
		invalid bool
	}{
		{name: "no keys", cfg: APIConfig{Addr: "localhost:8145"}},
		{name: "valid key", cfg: APIConfig{Addr: "localhost:8145", Authn: api.AuthnConfig{Keys: []string{validKey}}}},
		{name: "short key", cfg: APIConfig{Addr: "localhost:8145", Authn: api.AuthnConfig{Keys: []string{validKey, "tooshort"}}}, invalid: true},
		{name: "short key without API", cfg: APIConfig{Authn: api.AuthnConfig{Keys: []string{"tooshort"}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.validate()
			if !tt.invalid {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "tooshort", "the error must not reveal the key")
		})
	}
}

func TestAPIConfig_Validate_ObservabilityAddr(t *testing.T) {
	const (
		apiAddr           = "localhost:8145"
		observabilityAddr = "localhost:6060"
	)

	tests := []struct {
		name     string
		cfg      APIConfig
		expected error
	}{
		{name: "unset", cfg: APIConfig{Addr: apiAddr}},
		{name: "unset without API", cfg: APIConfig{}},
		{name: "metrics only", cfg: APIConfig{Addr: apiAddr, ObservabilityAddr: observabilityAddr, Metrics: true}},
		{name: "profiling only", cfg: APIConfig{Addr: apiAddr, ObservabilityAddr: observabilityAddr, Profiling: true}},
		{name: "unix socket", cfg: APIConfig{Addr: apiAddr, ObservabilityAddr: "unix:/var/run/observability", Metrics: true}},
		{name: "without API", cfg: APIConfig{ObservabilityAddr: observabilityAddr, Metrics: true}},
		{name: "equal to API address", cfg: APIConfig{Addr: apiAddr, ObservabilityAddr: apiAddr, Metrics: true}, expected: errorObservabilityAddrIsAPI},
		{name: "nothing to serve", cfg: APIConfig{Addr: apiAddr, ObservabilityAddr: observabilityAddr}, expected: errorObservabilityNothing},
		{name: "nothing to serve without API", cfg: APIConfig{ObservabilityAddr: observabilityAddr}, expected: errorObservabilityNothing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.validate()
			if tt.expected != nil {
				require.ErrorIs(t, err, tt.expected)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidate(t *testing.T) {
	var tests = []struct {
		name        string
		input       *Config
		expectedErr error
	}{
		{"new", newDefault(), errorEmptyDBPath},
		{"valid config",
			&Config{
				DB: DBConfig{
					Path: defaults.DBPath,
				},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{
							BlockSize: 1024 * 1024,
							NumBlocks: 2,
						},
					},
				},
			},
			nil,
		},
		{"valid config extended",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
					},
				},
				API: APIConfig{
					Addr:  "unix:/var/run/goprobe.sock",
					Authn: api.AuthnConfig{Keys: []string{"testtesttesttesttesttesttesttesttesttesttesttesttesttesttesttesttesttesttesttest"}},
				},
			},
			nil,
		},
		{"empty DB path",
			&Config{
				DB: DBConfig{},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{
							BlockSize: 1024 * 1024,
							NumBlocks: 2,
						},
					},
				},
			},
			errorEmptyDBPath,
		},
		{"no iface config provided",
			&Config{
				DB:         DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{},
			},
			errorNoInterfacesSpecified,
		},
		{"no ring buffer config",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						Promisc: true,
					},
				},
			},
			errorNoRingBufferConfig,
		},
		{"faulty ring buffer config",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{},
					},
				},
			},
			errorRingBufferBlockSize,
		},
		{"faulty ring buffer config: empty num blocks",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024},
					},
				},
			},
			errorRingBufferNumBlocks,
		},
		{"missing API addr (don't parse API if not set)",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
					},
				},
				API: APIConfig{
					Authn: api.AuthnConfig{Keys: []string{"testtesttesttesttesttesttesttesttesttesttesttesttesttesttesttesttesttesttesttest"}},
				},
			},
			nil,
		},
		{"invalid / missing rate limit continuous rate value",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
					},
				},
				API: APIConfig{
					Addr: "unix:/var/run/goprobe.sock",
					QueryRateLimit: QueryRateLimitConfig{
						MaxBurst: 3,
					},
				},
			},
			errorInvalidAPIQueryRateLimit,
		},
		{"invalid / missing rate limit burst rate value",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
					},
				},
				API: APIConfig{
					Addr: "unix:/var/run/goprobe.sock",
					QueryRateLimit: QueryRateLimitConfig{
						MaxReqPerSecond: 1.0,
					},
				},
			},
			errorInvalidAPIQueryRateLimit,
		},
		{"max concurrent value",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
					},
				},
				API: APIConfig{
					Addr: "unix:/var/run/goprobe.sock",
					QueryRateLimit: QueryRateLimitConfig{
						MaxConcurrent: -10,
					},
				},
			},
			errorInvalidAPIQueryRateLimit,
		},
		{"capture disabled with other settings",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						Disable:    true,
						Promisc:    true,
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
					},
				},
			},
			errorSettingsWithCaptureDisabled,
		},
		{"capture disabled without other settings",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						Disable: true,
					},
				},
			},
			nil,
		},
		{"autodetection requires other interfaces to not be configured",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
				},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
					},
				},
			},
			errorInterfaceConfigPresentWithAutoDetectionEnabled,
		},
		{"valid autodetection settings",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
				},
			},
			nil,
		},
		{"regex matcher interface valid",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				Interfaces: Ifaces{
					"/eth[0-9]/": CaptureConfig{
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
					},
				},
			},
			nil,
		},
		{"regex matcher requires disable when autodetect present",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
				},
				Interfaces: Ifaces{
					"/eth[0-9]/": CaptureConfig{
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
					},
				},
			},
			errorInterfaceConfigPresentWithAutoDetectionEnabled,
		},
		{"autodetection with valid default config",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
				},
			},
			nil,
		},
		{"autodetection with invalid default config - no ring buffer",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
				},
			},
			nil,
		},
		{"autodetection with valid exclude list",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
					Exclude: []string{"lo", "docker0", "veth0"},
				},
			},
			nil,
		},
		{"autodetection with valid regex exclude pattern",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
					Exclude: []string{"/^lo$/", "/^docker[0-9]+$/", "/^veth[a-f0-9]+$/"},
				},
			},
			nil,
		},
		{"autodetection with mixed exclude patterns",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
					Exclude: []string{"lo", "/^docker[0-9]+$/", "veth0", "/^br-[a-f0-9]+$/"},
				},
			},
			nil,
		},
		{"autodetection disabled with invalid config should pass",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: false,
					Exclude: []string{"/(?P<invalid>/"}, // Invalid regex, but okay since disabled
				},
				Interfaces: Ifaces{
					"eth0": CaptureConfig{
						RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
					},
				},
			},
			nil,
		},
		{"autodetection with empty exclude list",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
					Exclude: []string{},
				},
			},
			nil,
		},
	}

	// run tests
	for _, test := range tests {
		test := test
		// run each case as a sub test
		t.Run(test.name, func(t *testing.T) {
			err := test.input.Validate()
			t.Log(test.input)
			assert.ErrorIs(t, err, test.expectedErr)
		})
	}
}

func TestValidateAutoDetectionRegexErrors(t *testing.T) {
	var tests = []struct {
		name              string
		input             *Config
		expectedErrString string
	}{
		{"autodetection with invalid regex exclude pattern - unclosed bracket",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
					Exclude: []string{"/^eth[0-9$/"},
				},
			},
			"invalid regexp exclusion pattern",
		},
		{"autodetection with invalid regex exclude pattern - bad syntax",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
					Exclude: []string{"/(?P<invalid>/"},
				},
			},
			"invalid regexp exclusion pattern",
		},
		{"autodetection with invalid regex - missing closing paren",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
					Exclude: []string{"/^(eth[0-9]+$/"},
				},
			},
			"invalid regexp exclusion pattern",
		},
		{"autodetection with invalid regex - empty pattern",
			&Config{
				DB: DBConfig{Path: defaults.DBPath},
				AutoDetection: AutoDetectionConfig{
					Enabled: true,
					Exclude: []string{"//"},
				},
			},
			"", // Empty regex is actually valid
		},
	}

	// run tests
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			err := test.input.Validate()
			t.Log(test.input)
			if test.expectedErrString == "" {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), test.expectedErrString)
			}
		})
	}
}

func TestParse(t *testing.T) {
	var tests = []struct {
		name        string
		input       string
		expectedErr error
	}{
		{"valid config YAML",
			`db:
  path: /var/lib/goprobe/goprobe.db
interfaces:
  eth0:
   promisc: true
   ring_buffer:
      block_size: 1048576
      num_blocks: 2
`,
			nil,
		},
		{
			"valid config JSON",
			`
	{
		"db": {
			"path": "/var/lib/goprobe/goprobe.db"
		},
		"interfaces": {
			"eth0": {
				"promisc": true,
				"ring_buffer": {
					"block_size": 1048576,
					"num_blocks": 2
				}
			}
		}
	}
	`,
			nil,
		},
		{"malformed",
			`db`,
			errorUnmarshalConfig,
		},
		{"invalid",
			`db:`,
			errorEmptyDBPath,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(test.input))
			assert.ErrorIs(t, err, test.expectedErr)
		})
	}
}

func TestParsePreservesDottedInterfaceNames(t *testing.T) {
	const input = `db:
  path: /tmp/db
interfaces:
  eth40.1:
    ring_buffer:
      block_size: 1048576
      num_blocks: 4
  eth40.6:
    ring_buffer:
      block_size: 1048576
      num_blocks: 4
`

	cfg, err := Parse(strings.NewReader(input))
	assert.NoError(t, err)
	if !assert.NotNil(t, cfg) {
		return
	}

	assert.Contains(t, cfg.Interfaces, "eth40.1")
	assert.Contains(t, cfg.Interfaces, "eth40.6")
	assert.NotContains(t, cfg.Interfaces, "eth40")
	assert.Equal(t, &RingBufferConfig{BlockSize: 1048576, NumBlocks: 4}, cfg.Interfaces["eth40.1"].RingBuffer)
}

func TestIsRegexpInterfaceMatcher(t *testing.T) {
	var tests = []struct {
		name     string
		iface    IfaceName
		expected bool
	}{
		{
			name:     "plain interface name",
			iface:    "eth0",
			expected: false,
		},
		{
			name:     "no closing slash",
			iface:    "/eth[0-9]",
			expected: false,
		},
		{
			name:     "no opening slash",
			iface:    "eth[0-9]/",
			expected: false,
		},
		{
			name:     "valid regex",
			iface:    "/eth[0-9]/",
			expected: true,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expected, IsRegexpInterfaceMatcher(test.iface))
		})
	}
}

func TestHasRegexpMatching(t *testing.T) {
	var tests = []struct {
		name               string
		ifaces             Ifaces
		expectedMatch      string
		expectedFound      bool
		expectedErrContain string
	}{
		{
			name: "no regex matchers",
			ifaces: Ifaces{
				"eth0": CaptureConfig{
					RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
				},
			},
			expectedMatch:      "",
			expectedFound:      false,
			expectedErrContain: "",
		},
		{
			name: "single regex matcher",
			ifaces: Ifaces{
				"/eth[0-9]/": CaptureConfig{
					RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
				},
			},
			expectedMatch:      "eth[0-9]",
			expectedFound:      true,
			expectedErrContain: "",
		},
		{
			name: "multiple regex matchers",
			ifaces: Ifaces{
				"/eth[0-9]/": CaptureConfig{
					RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
				},
				"/wlan[0-9]/": CaptureConfig{
					RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
				},
			},
			expectedMatch:      "eth[0-9]|wlan[0-9]",
			expectedFound:      true,
			expectedErrContain: "",
		},
		{
			name: "invalid regex matcher",
			ifaces: Ifaces{
				"/eth[0-9/": CaptureConfig{
					RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
				},
			},
			expectedMatch:      "eth[0-9",
			expectedFound:      true,
			expectedErrContain: "missing closing ]",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			matcher, found, err := test.ifaces.Matcher()
			if test.expectedErrContain != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), test.expectedErrContain)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, test.expectedFound, found)
			if test.expectedFound {
				// There may be multiple regex matchers, join them for comparison
				var patterns []string
				for re := range matcher.regexpMatchers {
					patterns = append(patterns, re.String())
				}
				// Sort patterns for deterministic comparison
				sort.Strings(patterns)
				assert.Equal(t, test.expectedMatch, strings.Join(patterns, "|"))
			} else {
				assert.NotNil(t, matcher)
				assert.Equal(t, 0, len(matcher.regexpMatchers))
			}
		})
	}
}

func TestIfaceMatcherFindMatch(t *testing.T) {
	// Define test configs
	validConfig := CaptureConfig{
		RingBuffer: &RingBufferConfig{BlockSize: 1024 * 1024, NumBlocks: 2},
		Promisc:    true,
	}

	anotherConfig := CaptureConfig{
		RingBuffer:  &RingBufferConfig{BlockSize: 2048 * 1024, NumBlocks: 4},
		IgnoreVLANs: true,
	}

	var tests = []struct {
		name           string
		ifaces         Ifaces
		searchIface    string
		expectedFound  bool
		expectedConfig CaptureConfig
	}{
		// Positive cases - matching with valid configs
		{
			name: "direct match - single interface",
			ifaces: Ifaces{
				"eth0": validConfig,
			},
			searchIface:    "eth0",
			expectedFound:  true,
			expectedConfig: validConfig,
		},
		{
			name: "direct match - multiple interfaces",
			ifaces: Ifaces{
				"eth0": validConfig,
				"eth1": anotherConfig,
			},
			searchIface:    "eth1",
			expectedFound:  true,
			expectedConfig: anotherConfig,
		},
		{
			name: "regex match - simple pattern",
			ifaces: Ifaces{
				"/^eth[0-9]+$/": validConfig,
			},
			searchIface:    "eth0",
			expectedFound:  true,
			expectedConfig: validConfig,
		},
		{
			name: "regex match - complex pattern",
			ifaces: Ifaces{
				"/^(eth|ens)[0-9]+$/": validConfig,
			},
			searchIface:    "ens33",
			expectedFound:  true,
			expectedConfig: validConfig,
		},
		{
			name: "regex match - multiple patterns, first matches",
			ifaces: Ifaces{
				"/^eth[0-9]+$/":  validConfig,
				"/^wlan[0-9]+$/": anotherConfig,
			},
			searchIface:    "eth5",
			expectedFound:  true,
			expectedConfig: validConfig,
		},
		{
			name: "regex match - multiple patterns, second matches",
			ifaces: Ifaces{
				"/^eth[0-9]+$/":  validConfig,
				"/^wlan[0-9]+$/": anotherConfig,
			},
			searchIface:    "wlan0",
			expectedFound:  true,
			expectedConfig: anotherConfig,
		},
		{
			name: "direct match takes precedence over regex",
			ifaces: Ifaces{
				"eth0":          anotherConfig,
				"/^eth[0-9]+$/": validConfig,
			},
			searchIface:    "eth0",
			expectedFound:  true,
			expectedConfig: anotherConfig, // Direct match wins
		},
		{
			name: "mixed direct and regex - regex matches",
			ifaces: Ifaces{
				"eth0":          validConfig,
				"/^eth[0-9]+$/": anotherConfig,
			},
			searchIface:    "eth5",
			expectedFound:  true,
			expectedConfig: anotherConfig,
		},
		// Negative cases - no match
		{
			name: "no match - interface not found",
			ifaces: Ifaces{
				"eth0": validConfig,
			},
			searchIface:    "eth1",
			expectedFound:  false,
			expectedConfig: CaptureConfig{},
		},
		{
			name: "no match - regex doesn't match",
			ifaces: Ifaces{
				"/^eth[0-9]+$/": validConfig,
			},
			searchIface:    "wlan0",
			expectedFound:  false,
			expectedConfig: CaptureConfig{},
		},
		{
			name: "no match - multiple regexes, none match",
			ifaces: Ifaces{
				"/^eth[0-9]+$/":  validConfig,
				"/^wlan[0-9]+$/": anotherConfig,
			},
			searchIface:    "docker0",
			expectedFound:  false,
			expectedConfig: CaptureConfig{},
		},
		{
			name:           "no match - empty matcher",
			ifaces:         Ifaces{},
			searchIface:    "eth0",
			expectedFound:  false,
			expectedConfig: CaptureConfig{},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			matcher, _, err := test.ifaces.Matcher()
			assert.NoError(t, err)
			assert.NotNil(t, matcher)

			cfg, found := matcher.FindMatch(test.searchIface)
			assert.Equal(t, test.expectedFound, found)

			if test.expectedFound {
				// Verify the returned config matches expected
				assert.Equal(t, test.expectedConfig.Promisc, cfg.Promisc)
				assert.Equal(t, test.expectedConfig.IgnoreVLANs, cfg.IgnoreVLANs)
				assert.Equal(t, test.expectedConfig.Disable, cfg.Disable)
				if test.expectedConfig.RingBuffer != nil {
					assert.NotNil(t, cfg.RingBuffer)
					assert.Equal(t, test.expectedConfig.RingBuffer.BlockSize, cfg.RingBuffer.BlockSize)
					assert.Equal(t, test.expectedConfig.RingBuffer.NumBlocks, cfg.RingBuffer.NumBlocks)
				}
			} else {
				// Verify empty config is returned
				assert.Equal(t, CaptureConfig{}, cfg)
			}
		})
	}
}

func TestAutoDetectionExcludeMatcherFindMatch(t *testing.T) {
	// Test FindMatch for exclusion matchers (negative case - match exists but config is empty)

	var tests = []struct {
		name          string
		autoDetection AutoDetectionConfig
		searchIface   string
		expectedFound bool
	}{
		// Exclusion cases - interface matches but config should be empty
		{
			name: "exclude direct match",
			autoDetection: AutoDetectionConfig{
				Enabled: true,
				Exclude: []IfaceName{"lo", "docker0"},
			},
			searchIface:   "lo",
			expectedFound: true,
		},
		{
			name: "exclude regex match",
			autoDetection: AutoDetectionConfig{
				Enabled: true,
				Exclude: []IfaceName{"/^veth[a-f0-9]+$/", "/^br-[a-f0-9]+$/"},
			},
			searchIface:   "veth1a2b3c",
			expectedFound: true,
		},
		{
			name: "exclude mixed - direct match",
			autoDetection: AutoDetectionConfig{
				Enabled: true,
				Exclude: []IfaceName{"lo", "/^docker[0-9]+$/", "virbr0"},
			},
			searchIface:   "virbr0",
			expectedFound: true,
		},
		{
			name: "exclude mixed - regex match",
			autoDetection: AutoDetectionConfig{
				Enabled: true,
				Exclude: []IfaceName{"lo", "/^docker[0-9]+$/", "virbr0"},
			},
			searchIface:   "docker0",
			expectedFound: true,
		},
		// Non-exclusion cases - interface doesn't match exclusion list
		{
			name: "not excluded - no match",
			autoDetection: AutoDetectionConfig{
				Enabled: true,
				Exclude: []IfaceName{"lo", "docker0"},
			},
			searchIface:   "eth0",
			expectedFound: false,
		},
		{
			name: "not excluded - regex no match",
			autoDetection: AutoDetectionConfig{
				Enabled: true,
				Exclude: []IfaceName{"/^veth[a-f0-9]+$/"},
			},
			searchIface:   "eth0",
			expectedFound: false,
		},
		{
			name: "empty exclude list",
			autoDetection: AutoDetectionConfig{
				Enabled: true,
				Exclude: []IfaceName{},
			},
			searchIface:   "eth0",
			expectedFound: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			matcher, _, err := test.autoDetection.ExcludeMatcher()
			assert.NoError(t, err)
			assert.NotNil(t, matcher)

			cfg, found := matcher.FindMatch(test.searchIface)
			assert.Equal(t, test.expectedFound, found)

			if test.expectedFound {
				// For exclusion matchers, config should always be empty
				assert.Equal(t, CaptureConfig{}, cfg)
				assert.Nil(t, cfg.RingBuffer)
				assert.False(t, cfg.Promisc)
				assert.False(t, cfg.IgnoreVLANs)
				assert.False(t, cfg.Disable)
				assert.Empty(t, cfg.ExtraBPFFilters)
			} else {
				// No match means empty config
				assert.Equal(t, CaptureConfig{}, cfg)
			}
		})
	}
}
