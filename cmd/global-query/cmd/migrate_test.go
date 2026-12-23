package cmd

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/els0r/goProbe/v4/cmd/global-query/pkg/conf"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestMigrateCommand_FlagsAndConfig(t *testing.T) {
	cmd := migrateCommand()

	window, err := cmd.Flags().GetDuration(migrateWindowFlag)
	require.NoError(t, err)
	require.Equal(t, 7*24*time.Hour, window)

	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set(conf.LogLevel, "info")
	viper.Set(conf.LogEncoding, "logfmt")

	require.ErrorContains(t, cmd.RunE(cmd, nil), "--"+conf.QuerierConfig)
}

func TestRunMigrate_ConfigToStdoutReportToStderr(t *testing.T) {
	addr := startStubSensor(t, sensorHostA, sensorIDA, 10)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, l.Close())

	tests := []struct {
		name        string
		config      string
		stdout      string
		unconverted bool
	}{
		{
			name:   "converted",
			config: fmt.Sprintf("edge-a:\n  addr: %s\n", addr),
			stdout: fmt.Sprintf("%s:\n  host: edge-a\n  addr: %s\n", sensorIDA, addr),
		},
		{
			name:        "unconverted",
			config:      fmt.Sprintf("edge-a:\n  addr: %s\nedge-c:\n  addr: %s\n", addr, l.Addr()),
			stdout:      fmt.Sprintf("%s:\n  host: edge-a\n  addr: %s\nedge-c:\n  addr: %s\n", sensorIDA, addr, l.Addr()),
			unconverted: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "querier.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tt.config), 0o600))

			var stdout, stderr bytes.Buffer

			err := runMigrate(t.Context(), path, time.Hour, 500*time.Millisecond, &stdout, &stderr)
			require.Equal(t, tt.stdout, stdout.String())
			require.Contains(t, stderr.String(), "edge-a -> "+sensorIDA)

			// the config on disk is not touched
			config, readErr := os.ReadFile(path)
			require.NoError(t, readErr)
			require.Equal(t, tt.config, string(config))

			if !tt.unconverted {
				require.NoError(t, err)
				return
			}

			require.ErrorIs(t, err, errUnconverted)
			require.Contains(t, stderr.String(), "edge-c: sensor unreachable")
		})
	}
}
