package cmd

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/els0r/goProbe/v4/cmd/global-query/pkg/conf"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckObservabilityAddr(t *testing.T) {
	const addr = "localhost:6060"

	tests := []struct {
		name      string
		args      []string
		env       map[string]string
		expected  string
		expectErr error
	}{
		{name: "unset"},
		{name: "unset with profiling", args: []string{"--profiling.enabled"}},
		{name: "valid", args: []string{"--server.observability_addr=" + addr, "--profiling.enabled"}, expected: addr},
		{name: "valid from env", args: []string{"--profiling.enabled"}, env: map[string]string{"SERVER_OBSERVABILITY_ADDR": addr}, expected: addr},
		{
			name:      "equal to server address",
			args:      []string{"--server.addr=" + addr, "--server.observability_addr=" + addr, "--profiling.enabled"},
			expectErr: errObservabilityAddrIsAPI,
		},
		{
			name:      "equal to default server address",
			args:      []string{"--server.observability_addr=" + conf.DefaultServerAddr, "--profiling.enabled"},
			expectErr: errObservabilityAddrIsAPI,
		},
		{name: "profiling off", args: []string{"--server.observability_addr=" + addr}, expectErr: errObservabilityNothing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "__"))
			viper.AutomaticEnv()
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			cmd, err := serverCommand()
			require.NoError(t, err)
			require.NoError(t, cmd.ParseFlags(tt.args))

			if tt.expectErr != nil {
				require.ErrorIs(t, checkObservabilityAddr(), tt.expectErr)
				// the server command must not start with a rejected address
				require.ErrorIs(t, serverEntrypoint(cmd, nil), tt.expectErr)
				return
			}
			require.NoError(t, checkObservabilityAddr())
			assert.Equal(t, tt.expected, viper.GetString(conf.ServerObservabilityAddr))
		})
	}
}

// TestServer_Observability pins where global-query serves pprof and that it serves no metrics
func TestServer_Observability(t *testing.T) {
	get := func(t *testing.T, client *http.Client, path string) int {
		t.Helper()
		resp, err := client.Get("http://unix" + path)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		return resp.StatusCode
	}

	t.Run("without address", func(t *testing.T) {
		configureServer(t, conf.DefaultAPIAuthzType)
		viper.Set(conf.ProfilingEnabled, true)
		apiClient := startConfiguredServer(t)

		assert.Equal(t, http.StatusOK, get(t, apiClient, "/debug/pprof/"))
		assert.Equal(t, http.StatusNotFound, get(t, apiClient, "/metrics"))
	})

	t.Run("with address", func(t *testing.T) {
		// a short directory: t.TempDir embeds the test name, which exceeds the unix socket path limit
		dir, err := os.MkdirTemp("", "gq")
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })
		socket := filepath.Join(dir, "o.sock")

		configureServer(t, conf.DefaultAPIAuthzType)
		viper.Set(conf.ProfilingEnabled, true)
		viper.Set(conf.ServerObservabilityAddr, "unix:"+socket)

		apiClient := startConfiguredServer(t)
		observabilityClient := &http.Client{Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return net.Dial("unix", socket)
			},
		}}

		// an answered API request proves that Serve has bound the observability address too
		assert.Equal(t, http.StatusNotFound, get(t, apiClient, "/debug/pprof/"))
		assert.Equal(t, http.StatusNotFound, get(t, apiClient, "/metrics"))
		assert.Equal(t, http.StatusOK, get(t, observabilityClient, "/debug/pprof/"))
		assert.Equal(t, http.StatusNotFound, get(t, observabilityClient, "/metrics"))
	})
}
