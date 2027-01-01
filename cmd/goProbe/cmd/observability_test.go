package cmd

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	gpconf "github.com/els0r/goProbe/v4/cmd/goProbe/config"
	"github.com/els0r/goProbe/v4/pkg/api"
	gpapi "github.com/els0r/goProbe/v4/pkg/api/goprobe"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestObservabilityAddrSetting(t *testing.T) {
	const (
		fileAddr = "localhost:6060"
		envAddr  = "localhost:6061"
		flagAddr = "unix:/var/run/goprobe-observability"
	)

	tests := []struct {
		name     string
		cfgAPI   string // additional lines of the api section
		env      string
		args     []string
		expected string
	}{
		{name: "unset"},
		{name: "config file", cfgAPI: "  observability_addr: " + fileAddr + "\n", expected: fileAddr},
		{name: "environment", env: envAddr, expected: envAddr},
		{name: "flag", args: []string{"--api.observability_addr=" + flagAddr}, expected: flagAddr},
		{name: "environment over config file", cfgAPI: "  observability_addr: " + fileAddr + "\n", env: envAddr, expected: envAddr},
		{name: "flag over environment", env: envAddr, args: []string{"--api.observability_addr=" + flagAddr}, expected: flagAddr},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			if tt.env != "" {
				t.Setenv("API_OBSERVABILITY_ADDR", tt.env)
			}
			configPath := filepath.Join(t.TempDir(), "goprobe.yaml")
			configContent := "db:\n  path: /tmp/db\nautodetection:\n  enabled: true\napi:\n  addr: localhost:8145\n  metrics: true\n  profiling: true\n" + tt.cfgAPI
			require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0o600))

			var cfg *gpconf.Config
			rootCmd, err := newRootCmd(func(_ context.Context, c *gpconf.Config) error {
				cfg = c
				return nil
			})
			require.NoError(t, err)
			rootCmd.SetArgs(append([]string{"--config=" + configPath}, tt.args...))
			require.NoError(t, rootCmd.Execute())
			require.NotNil(t, cfg)
			assert.Equal(t, tt.expected, cfg.API.ObservabilityAddr)

			// the API serves the routes only without an address of their own
			expected := http.StatusOK
			if tt.expected != "" {
				expected = http.StatusNotFound
			}
			apiServer := newAPIServer(context.Background(), cfg, nil, nil, nil)
			require.NotNil(t, apiServer)
			for _, path := range []string{"/metrics", "/debug/pprof/"} {
				rec := httptest.NewRecorder()
				apiServer.API().Adapter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
				assert.Equal(t, expected, rec.Code, path)
			}
		})
	}
}

func TestNewAPIServer_Addresses(t *testing.T) {
	tests := []struct {
		name     string
		cfg      gpconf.APIConfig
		expected bool
	}{
		{name: "neither", cfg: gpconf.APIConfig{Metrics: true}},
		{name: "API", cfg: gpconf.APIConfig{Metrics: true, Addr: "localhost:8145"}, expected: true},
		{name: "observability", cfg: gpconf.APIConfig{Metrics: true, ObservabilityAddr: "localhost:6060"}, expected: true},
		{name: "both", cfg: gpconf.APIConfig{Metrics: true, Addr: "localhost:8145", ObservabilityAddr: "localhost:6060"}, expected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			apiServer := newAPIServer(context.Background(), &gpconf.Config{API: tt.cfg}, nil, nil, nil)
			assert.Equal(t, tt.expected, apiServer != nil)
		})
	}
}

// TestObservabilityWithoutAPI pins that goProbe serves /metrics, including the capture metrics
// of the shared registry, and /debug/pprof without api.addr, and no API route
func TestObservabilityWithoutAPI(t *testing.T) {
	viper.Reset()

	// a short directory: t.TempDir embeds the test name, which can exceed the socket path limit
	dir, err := os.MkdirTemp("", "gp")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })
	socket := filepath.Join(dir, "o.sock")

	registry := prometheus.NewRegistry()
	registry.MustRegister(prometheus.NewCounter(prometheus.CounterOpts{Name: "test_capture_total", Help: "test"}))

	apiServer := newAPIServer(context.Background(), &gpconf.Config{
		API: gpconf.APIConfig{ObservabilityAddr: "unix:" + socket, Metrics: true, Profiling: true},
	}, nil, nil, registry)
	require.NotNil(t, apiServer)

	served := make(chan error, 1)
	go func() { served <- apiServer.Serve() }()
	t.Cleanup(func() { assert.NoError(t, apiServer.Shutdown(context.Background())) })

	dial := func(context.Context, string, string) (net.Conn, error) { return net.Dial("unix", socket) }
	require.Eventually(t, func() bool {
		conn, err := dial(context.Background(), "", "")
		return err == nil && conn.Close() == nil
	}, 5*time.Second, 10*time.Millisecond)

	client := &http.Client{Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}}
	get := func(path string) (int, string) {
		resp, err := client.Get("http://unix" + path)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		return resp.StatusCode, string(body)
	}

	status, body := get("/metrics")
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, "test_capture_total 0")
	status, _ = get("/debug/pprof/")
	assert.Equal(t, http.StatusOK, status)
	for _, path := range []string{api.QueryRoute, gpapi.StatusRoute, gpapi.ConfigRoute, api.HealthRoute} {
		status, _ = get(path)
		assert.Equal(t, http.StatusNotFound, status, path)
	}

	require.NoError(t, apiServer.Shutdown(context.Background()))
	select {
	case err := <-served:
		require.ErrorIs(t, err, http.ErrServerClosed)
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after Shutdown")
	}
}
