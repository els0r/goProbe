package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/els0r/goProbe/v4/cmd/global-query/pkg/conf"
	"github.com/els0r/goProbe/v4/cmd/global-query/pkg/migrate"
	"github.com/els0r/goProbe/v4/pkg/version"
	"github.com/els0r/telemetry/logging"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

const (
	migrateCmdName = "migrate-querier-config"

	migrateWindowFlag  = "window"
	migrateTimeoutFlag = "sensor-timeout"
)

// errUnconverted denotes a migration that left entries under their former key
var errUnconverted = errors.New("querier config entries left unconverted")

// migrateCommand rekeys the querier config by the host IDs its sensors report
func migrateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   migrateCmdName,
		Short: "Rekey the querier config by the host IDs its sensors report",
		Long: `Queries the sensor of every entry of the querier config (--` + conf.QuerierConfig + `) and
prints the config rekeyed by the host_id each sensor reports to stdout, with the former key
as host. The mapping and the entries left under their key, with the reason, go to stderr.
The querier config itself is not modified. Comments, anchors and aliases are not preserved.

An entry is left unconverted if it has no settings, or if its sensor is unreachable, returns
no rows in the window, reports an empty, UNKNOWN or uninitialized host ID or mixed host IDs, or
reports a host ID another entry is keyed by or claimed first. The command then exits with an
error.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// stdout carries the config: logs go to stderr
			if _, err := logging.Init(logging.LevelFromString(viper.GetString(conf.LogLevel)), logging.Encoding(viper.GetString(conf.LogEncoding)),
				logging.WithVersion(version.Short()),
				logging.WithOutput(cmd.ErrOrStderr()),
				logging.WithErrorOutput(cmd.ErrOrStderr()),
			); err != nil {
				return fmt.Errorf("failed to initialize logger: %w", err)
			}

			window, err := cmd.Flags().GetDuration(migrateWindowFlag)
			if err != nil {
				return err
			}

			timeout, err := cmd.Flags().GetDuration(migrateTimeoutFlag)
			if err != nil {
				return err
			}

			return runMigrate(cmd.Context(), viper.GetString(conf.QuerierConfig), window, timeout, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}

	cmd.Flags().Duration(migrateWindowFlag, migrate.DefaultWindow, "time window before now the sensors are queried over")
	cmd.Flags().Duration(migrateTimeoutFlag, migrate.DefaultTimeout, "time each sensor has to answer")

	return cmd
}

// runMigrate migrates the querier config at path, writing the rekeyed config to stdout and the
// report to stderr
func runMigrate(ctx context.Context, path string, window, timeout time.Duration, stdout, stderr io.Writer) error {
	if path == "" {
		return fmt.Errorf("no querier config given: set --%s", conf.QuerierConfig)
	}

	if window <= 0 || timeout <= 0 {
		return fmt.Errorf("--%s and --%s must be positive", migrateWindowFlag, migrateTimeoutFlag)
	}

	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("failed to open querier config: %w", err)
	}
	defer func() { _ = f.Close() }()

	out, report, err := migrate.Migrate(ctx, f, migrate.SensorQuery(window, timeout), migrate.DefaultMaxConcurrent)
	if err != nil {
		return err
	}

	if _, err := stdout.Write(out); err != nil {
		return fmt.Errorf("failed to write querier config: %w", err)
	}

	if err := report.Print(stderr); err != nil {
		return fmt.Errorf("failed to write report: %w", err)
	}

	if n := len(report.Unconverted); n > 0 {
		return fmt.Errorf("%w: %d", errUnconverted, n)
	}

	return nil
}
