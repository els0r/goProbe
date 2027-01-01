// Package cmd contains the goProbe command line interface implementation
package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/els0r/goProbe/v4/pkg/api/server"
	"github.com/els0r/goProbe/v4/pkg/capture"
	"github.com/els0r/goProbe/v4/pkg/conf"
	"github.com/els0r/goProbe/v4/pkg/version"
	"github.com/els0r/telemetry/logging"
	jsoniter "github.com/json-iterator/go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"golang.org/x/time/rate"

	gpconf "github.com/els0r/goProbe/v4/cmd/goProbe/config"
	gpserver "github.com/els0r/goProbe/v4/pkg/api/goprobe/server"
)

const shutdownGracePeriod = 30 * time.Second

var (
	defaultRequestDurationHistogramBins = []float64{0.01, 0.05, 0.1, 0.25, 1, 5, 10, 30, 60, 300}
)

// Execute is the main entry point for the goProbe command line application
func Execute() error {
	rootCmd, err := newRootCmd(run)
	if err != nil {
		return err
	}

	rootCmd.AddCommand(newVersionCmd())

	return rootCmd.Execute()
}

// runFunc is the type of the function that is called when the root command is executed. It's defined
// mainly for testing purposes
type runFunc func(ctx context.Context, cfg *gpconf.Config) error

func newRootCmd(run runFunc) (*cobra.Command, error) {
	cfg := &gpconf.Config{}

	rootCmd := &cobra.Command{
		Use:   "goProbe",
		Short: "goProbe is a network traffic metadata capture tool",
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			err := initConfig(cfg)
			if err != nil {
				return fmt.Errorf("failed to initialize configuration: %w", err)
			}

			if err := checkKeysFlagWithProfiling(cmd, cfg); err != nil {
				return err
			}

			if err := cfg.Validate(); err != nil {
				return fmt.Errorf("invalid configuration: %w", err)
			}

			if err := initLogging(); err != nil {
				return err
			}
			warnLegacyKeys()
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd.Context(), cfg)
		},
	}

	err := registerFlags(rootCmd, cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to register flags: %w", err)
	}

	return rootCmd, nil
}

const (
	flagOpenAPISpecOutfile = "openapi.spec-outfile"

	dbKey             = "db"
	flagDBPath        = dbKey + ".path"
	flagDBEncoderType = dbKey + ".encoder_type"
	flagDBPermissions = dbKey + ".permissions"

	autodetectionKey         = "autodetection"
	flagAutodetectionEnabled = autodetectionKey + ".enabled"
	flagAutodetectionExclude = autodetectionKey + ".exclude"

	flagSyslogFlows = "syslog_flows"

	apiKey                             = "api"
	flagAPIAddr                        = apiKey + ".addr"
	flagAPIObservabilityAddr           = apiKey + ".observability_addr"
	flagAPIMetrics                     = apiKey + ".metrics"
	flagAPIDisableIfaceMetrics         = apiKey + ".disable_iface_metrics"
	flagAPIProfiling                   = apiKey + ".profiling"
	flagAPITimeout                     = apiKey + ".request_timeout"
	flagAPILegacyKeys                  = apiKey + ".keys"
	flagAPIAuthnKeys                   = apiKey + ".authn.keys"
	flagAPIAuthnKeysFile               = apiKey + ".authn.keys_file"
	flagAPIQueryRateLimitMaxReq        = apiKey + ".query_rate_limit.max_req_per_sec"
	flagAPIQueryRateLimitMaxBurst      = apiKey + ".query_rate_limit.max_burst"
	flagAPIQueryRateLimitMaxConcurrent = apiKey + ".query_rate_limit.max_concurrent"

	localBuffersKey            = "local_buffers"
	flagLocalBuffersSizeLimit  = localBuffersKey + ".size_limit"
	flagLocalBuffersNumBuffers = localBuffersKey + ".num_buffers"
)

func registerFlags(cmd *cobra.Command, cfg *gpconf.Config) error {
	if cfg == nil {
		return fmt.Errorf("configuration must not be nil")
	}

	pflags := cmd.PersistentFlags()

	if err := conf.RegisterFlags(cmd); err != nil {
		return fmt.Errorf("failed to register common flags: %w", err)
	}

	// NOTE: this is a breaking change compared to the previous flag parsing implementation
	// needs a deprecation notice for 4.2
	pflags.String(flagOpenAPISpecOutfile, "", "write OpenAPI 3.0.3 spec to output file and exit")

	// db config bindings
	pflags.StringVar(&cfg.DB.Path, flagDBPath, "", "path to database directory")
	pflags.StringVar(&cfg.DB.EncoderType, flagDBEncoderType, "", "database encoder type")
	pflags.Uint32(flagDBPermissions, 0, "database file permissions")

	// autodetect config bindings
	pflags.BoolVar(&cfg.AutoDetection.Enabled, flagAutodetectionEnabled, false, "enable auto-detection of interfaces")
	pflags.StringSliceVar(&cfg.AutoDetection.Exclude, flagAutodetectionExclude, nil, "list of interface names to exclude from auto-detection")

	// top-level config bindings
	pflags.BoolVar(&cfg.SyslogFlows, flagSyslogFlows, false, "enable syslog flow logging")

	// api config bindings (optional section)
	pflags.StringVar(&cfg.API.Addr, flagAPIAddr, "", "API server address")
	pflags.StringVar(&cfg.API.ObservabilityAddr, flagAPIObservabilityAddr, "", "address (host:port or unix:/path) serving /metrics and /debug/pprof without authentication, with or without "+flagAPIAddr+"; restrict access to it (empty = serve them on "+flagAPIAddr+")")
	pflags.BoolVar(&cfg.API.Metrics, flagAPIMetrics, false, "enable API metrics")
	pflags.BoolVar(&cfg.API.DisableIfaceMetrics, flagAPIDisableIfaceMetrics, false, "disable per-interface metrics")
	pflags.BoolVar(&cfg.API.Profiling, flagAPIProfiling, false, "enable API profiling")
	pflags.IntVar(&cfg.API.Timeout, flagAPITimeout, 0, "API request timeout in seconds")
	pflags.StringSliceVar(&cfg.API.Authn.Keys, flagAPIAuthnKeys, nil, "API keys; once set, every API operation except health, readiness and info requires one as 'Authorization: Bearer <key>'. Without keys the API is open. Rejected with "+flagAPIProfiling+", which exposes the command line: use "+flagAPIAuthnKeysFile+" or "+envAPIAuthnKeys)
	pflags.StringVar(&cfg.API.Authn.KeysFile, flagAPIAuthnKeysFile, "", "file with one API key per line (# comments and blank lines skipped), merged with "+flagAPIAuthnKeys+"; read at startup only")
	// accepted so that a sensor started with the flag of v4.2.13 still starts; it feeds only warnLegacyKeys
	pflags.StringSlice(flagAPILegacyKeys, nil, "")
	if err := pflags.MarkDeprecated(flagAPILegacyKeys, "API keys are not enforced with it: use --"+flagAPIAuthnKeysFile+" or --"+flagAPIAuthnKeys); err != nil {
		return fmt.Errorf("failed to deprecate flag %s: %w", flagAPILegacyKeys, err)
	}
	pflags.Float64(flagAPIQueryRateLimitMaxReq, 0, "maximum query requests per second")
	pflags.IntVar(&cfg.API.QueryRateLimit.MaxBurst, flagAPIQueryRateLimitMaxBurst, 0, "maximum query burst size")
	pflags.IntVar(&cfg.API.QueryRateLimit.MaxConcurrent, flagAPIQueryRateLimitMaxConcurrent, 0, "maximum concurrent queries")

	// local_buffers config bindings (optional section)
	pflags.IntVar(&cfg.LocalBuffers.SizeLimit, flagLocalBuffersSizeLimit, 0, "local buffer size limit")
	pflags.IntVar(&cfg.LocalBuffers.NumBuffers, flagLocalBuffersNumBuffers, 0, "number of local buffers")

	return viper.BindPFlags(pflags)
}

// envAPIAuthnKeys is the environment variable viper maps to flagAPIAuthnKeys
const envAPIAuthnKeys = "API_AUTHN_KEYS"

// errKeysFlagWithProfiling denotes API keys passed on the command line while profiling is enabled:
// the pprof cmdline endpoint serves the process arguments, keys included
var errKeysFlagWithProfiling = errors.New("--" + flagAPIAuthnKeys + " cannot be used with " + flagAPIProfiling +
	" enabled, since /debug/pprof/cmdline exposes the command line: pass the keys with --" + flagAPIAuthnKeysFile + " or " + envAPIAuthnKeys)

func checkKeysFlagWithProfiling(cmd *cobra.Command, cfg *gpconf.Config) error {
	if cfg.API.Profiling && cmd.Flags().Changed(flagAPIAuthnKeys) {
		return errKeysFlagWithProfiling
	}
	return nil
}

// legacyKeySettings are the API key settings goProbe accepted without enforcing them. They
// are ignored: keys are configured under api.authn
var legacyKeySettings = []string{flagAPILegacyKeys, apiKey + ".keys_file"}

const msgLegacyKeys = "ignoring API keys set with api.keys / api.keys_file (API_KEYS / API_KEYS_FILE), they are not enforced: configure " +
	flagAPIAuthnKeys + " or " + flagAPIAuthnKeysFile + " instead"

// warnLegacyKeys logs a warning naming every legacy key setting set in the config file, the
// environment or, for api.keys, the deprecated flag
func warnLegacyKeys() {
	var set []string
	for _, key := range legacyKeySettings {
		if viper.IsSet(key) {
			set = append(set, key)
		}
	}
	if len(set) == 0 {
		return
	}
	logging.Logger().Warn(msgLegacyKeys, "settings", set)
}

// initConfig reads in config file and ENV variables if set.
func initConfig(cfg *gpconf.Config) error {
	if cfg == nil {
		return fmt.Errorf("configuration must not be nil")
	}

	loadedCfg, err := loadConfig()
	if err != nil {
		return err
	}

	cfg.DB = loadedCfg.DB
	cfg.AutoDetection = loadedCfg.AutoDetection
	cfg.Interfaces = loadedCfg.Interfaces
	cfg.SyslogFlows = loadedCfg.SyslogFlows
	cfg.API = loadedCfg.API
	cfg.LocalBuffers = loadedCfg.LocalBuffers

	if cfg.Interfaces == nil {
		cfg.Interfaces = make(gpconf.Ifaces)
	}

	// The keys file is read once at startup: config reloads only update the interfaces, so
	// a key file that is rotated or removed later neither changes the API keys nor fails a reload
	if err := cfg.API.Authn.LoadKeysFile(); err != nil {
		return fmt.Errorf("failed to load API keys: %w", err)
	}

	return nil
}

func loadConfig() (*gpconf.Config, error) {
	cfg := &gpconf.Config{
		Interfaces: make(gpconf.Ifaces),
	}

	if cfg.Interfaces == nil {
		cfg.Interfaces = make(gpconf.Ifaces)
	}

	path := viper.GetString(conf.ConfigFile)
	if path != "" {
		viper.SetConfigFile(path)

		err := viper.ReadInConfig()
		if err != nil {
			return nil, fmt.Errorf("failed to read configuration file: %w", err)
		}
	}

	// Configure key replacer for both config files and environment variables
	// This allows config file keys with underscores (e.g., encoder_type, syslog_flows)
	// to be accessed via flag keys with underscores (e.g., db.encoder_type, syslog_flows)
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "__"))
	viper.AutomaticEnv()

	err := viper.Unmarshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to parse configuration: %w", err)
	}

	if rawInterfaces := viper.Get("interfaces"); rawInterfaces != nil {
		ifaces, err := decodeInterfaces(rawInterfaces)
		if err != nil {
			return nil, fmt.Errorf("failed to parse interface configuration: %w", err)
		}
		cfg.Interfaces = ifaces
	}
	if cfg.DB.EncoderType == "" {
		cfg.DB.EncoderType = "lz4"
	}

	// Type conversions for types that viper can't unmarshal directly

	// DB permissions: uint32 to fs.FileMode
	cfg.DB.Permissions = os.FileMode(viper.GetUint32(flagDBPermissions))

	// API QueryRateLimit: float64 to rate.Limit
	if viper.IsSet(flagAPIQueryRateLimitMaxReq) {
		cfg.API.QueryRateLimit.MaxReqPerSecond = rate.Limit(viper.GetFloat64(flagAPIQueryRateLimitMaxReq))
	}

	return cfg, nil
}

func decodeInterfaces(raw any) (gpconf.Ifaces, error) {
	b, err := jsoniter.Marshal(raw)
	if err != nil {
		return nil, err
	}

	ifaces := make(gpconf.Ifaces)
	if err := jsoniter.Unmarshal(b, &ifaces); err != nil {
		return nil, err
	}

	return ifaces, nil
}

func initLogging() error {
	// Initialize logger
	appVersion := version.Short()
	loggerOpts := []logging.Option{
		logging.WithVersion(appVersion),
	}

	dst := viper.GetString(conf.LogDestination)
	if dst != "" {
		loggerOpts = append(loggerOpts, logging.WithFileOutput(dst))
	}

	_, err := logging.Init(
		logging.LevelFromString(viper.GetString(conf.LogLevel)),
		logging.Encoding(viper.GetString(conf.LogEncoding)),
		loggerOpts...,
	)
	if err != nil {
		return fmt.Errorf("failed to initialize logger: %w", err)
	}

	return nil
}

func run(ctx context.Context, cfg *gpconf.Config) error {
	// A general note on error handling: Any errors encountered during startup that make it
	// impossible to run are logged to stderr before the program terminates with a
	// non-zero exit code.
	// Issues encountered during capture will be logged to syslog by default

	// cfg is the configuration PreRunE read and validated: everything started here takes its
	// settings from it. Only the monitor's reloads read the config file again
	configMonitor, err := newConfigMonitor(cfg)
	if err != nil {
		return err
	}

	logger := logging.FromContext(ctx)
	logger.Info("loaded configuration", "autodetection.enabled", cfg.AutoDetection.Enabled)

	// write spec and exit
	openAPIfile := viper.GetString(flagOpenAPISpecOutfile)
	if openAPIfile != "" {
		// skeleton server just for route registration. The keys only decide whether the spec
		// declares security
		err := server.GenerateSpec(context.Background(), openAPIfile, gpserver.New("127.0.0.1:8145", cfg.DB.Path, nil, nil,
			server.WithKeys(cfg.API.Authn.Keys...)))
		if err != nil {
			return fmt.Errorf("failed to generate OpenAPI spec: %w", err)
		}
		os.Exit(0)
	}

	// We quit on encountering SIGTERM or SIGINT (see further down)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	defer stop()

	// Initialize packet logger
	ifaces := make([]string, len(cfg.Interfaces))
	i := 0
	for k := range cfg.Interfaces {
		ifaces[i] = k
		i++
	}

	// Create DB directory if it doesn't exist already.
	// #nosec G301
	if err := os.MkdirAll(filepath.Clean(cfg.DB.Path), 0755); err != nil {
		return fmt.Errorf("failed to create database directory: %w", err)
	}

	// Create a shared prometheus registry so that capture metrics and the
	// /metrics endpoint use the same registry.
	var metricsRegistry *prometheus.Registry
	var cmOpts []capture.ManagerOption
	if cfg.API.Metrics {
		metricsRegistry = prometheus.NewRegistry()
		metricsRegistry.MustRegister(prometheus.NewGoCollector())
		metricsRegistry.MustRegister(prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}))

		var metricsOpts []capture.MetricsOption
		metricsOpts = append(metricsOpts, capture.WithRegistry(metricsRegistry))
		if cfg.API.DisableIfaceMetrics {
			metricsOpts = append(metricsOpts, capture.DisableIfaceTracking())
		}
		cmOpts = append(cmOpts, capture.WithMetrics(capture.NewMetrics(metricsOpts...)))
	}

	// None of the initialization steps failed.
	captureManager, err := capture.InitManager(ctx, cfg, cmOpts...)
	if err != nil {
		return fmt.Errorf("failed to initialize capture manager: %w", err)
	}

	// Initialize constant monitoring / reloading of the config file
	configMonitor.Start(ctx, captureManager.Update)

	// It doesn't make sense to monitor zero interfaces
	if len(cfg.Interfaces) == 0 && !cfg.AutoDetection.Enabled {
		return fmt.Errorf("no interfaces have been detected for monitoring")
	}

	// Limit the number of interfaces
	if len(cfg.Interfaces) > capture.MaxIfaces {
		return fmt.Errorf("cannot monitor more than %d interfaces", capture.MaxIfaces)
	}

	// create server and start listening for requests
	apiServer := newAPIServer(ctx, cfg, captureManager, configMonitor, metricsRegistry)
	if apiServer != nil {
		go func() {
			if cfg.API.Addr != "" {
				logger.Info("starting API server", "addr", cfg.API.Addr)
			}
			if cfg.API.ObservabilityAddr != "" {
				logger.Info("starting observability server", "addr", cfg.API.ObservabilityAddr)
			}
			err := apiServer.Serve()
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Fatalf("failed to spawn goProbe API server: %s", err)
			}
		}()
	}

	logger.Info("started goProbe")

	// listen for the interrupt signal
	<-ctx.Done()

	// restore default behavior on the interrupt signal and notify user of shutdown.
	stop()
	logger.Info("shutting down gracefully")

	// the context is used to inform the server it has ShutdownGracePeriod to wrap up the requests it is
	// currently handling
	fallbackCtx, cancel := context.WithTimeout(context.Background(), shutdownGracePeriod)
	defer cancel()

	// shut down running server resources, forcibly if need be
	if apiServer != nil {
		err := apiServer.Shutdown(fallbackCtx)
		if err != nil {
			return fmt.Errorf("forced shut down of goProbe API server: %w", err)
		}
	}

	captureManager.Close(fallbackCtx)
	logger.Info("graceful shut down completed")

	return nil
}

// newConfigMonitor returns the monitor of the config file, starting with the startup
// configuration cfg. It does not read the file: its reloads do, and they apply only the
// interface configuration, without reading the keys file
func newConfigMonitor(cfg *gpconf.Config) (*gpconf.Monitor, error) {
	configMonitor, err := gpconf.NewMonitor(viper.GetString(conf.ConfigFile), gpconf.WithInitialConfig(cfg))
	if err != nil {
		return nil, fmt.Errorf("failed to initialize config file monitor: %w", err)
	}
	configMonitor.SetLoader(loadConfig)
	return configMonitor, nil
}

// newAPIServer returns the API server with every setting, the listeners and the keys included,
// taken from the startup configuration cfg. With only api.observability_addr set, the server
// opens no API listener. It returns nil if neither address is set
func newAPIServer(ctx context.Context, cfg *gpconf.Config, captureManager *capture.Manager, configMonitor *gpconf.Monitor, metricsRegistry *prometheus.Registry) *gpserver.Server {
	if cfg.API.Addr == "" && cfg.API.ObservabilityAddr == "" {
		return nil
	}

	opts := []server.Option{

		// Set the release mode of GIN depending on the log level
		server.WithDebugMode(
			logging.LevelFromString(viper.GetString(conf.LogLevel)) == logging.LevelDebug,
		),
		server.WithProfiling(cfg.API.Profiling),

		// this line will enable not only HTTP request metrics, but also the default prometheus golang client
		// metrics for memory, cpu, gc performance, etc.
		server.WithMetrics(cfg.API.Metrics, defaultRequestDurationHistogramBins...),
		server.WithMetricsRegistry(metricsRegistry),
		server.WithObservabilityAddr(cfg.API.ObservabilityAddr),

		// enable global query rate limit if provided
		server.WithQueryRateLimit(cfg.API.QueryRateLimit.MaxReqPerSecond, cfg.API.QueryRateLimit.MaxBurst, cfg.API.QueryRateLimit.MaxConcurrent),
	}

	// without an API listener, there is nothing to secure
	if cfg.API.Addr != "" {
		logger := logging.FromContext(ctx)
		if keys := cfg.API.Authn.Keys; len(keys) > 0 {
			opts = append(opts, server.WithKeys(keys...))
			logger.Info("API requires a key", "keys", len(keys))
		} else {
			logger.Warn("API is open: no API keys configured", "hint", "set "+flagAPIAuthnKeysFile+" or "+flagAPIAuthnKeys)
		}
	}

	return gpserver.New(cfg.API.Addr, cfg.DB.Path, captureManager, configMonitor, opts...)
}
