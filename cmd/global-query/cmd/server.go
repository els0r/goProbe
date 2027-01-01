package cmd

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/els0r/goProbe/v4/cmd/global-query/pkg/conf"
	gqserver "github.com/els0r/goProbe/v4/pkg/api/globalquery/server"
	"github.com/els0r/goProbe/v4/pkg/api/server"
	"github.com/els0r/goProbe/v4/pkg/distributed"
	"github.com/els0r/goProbe/v4/plugins"
	"github.com/els0r/goProbe/v4/plugins/resolver/stringresolver"
	"github.com/els0r/telemetry/logging"
	"github.com/els0r/telemetry/tracing"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	_ "github.com/els0r/goProbe/plugins/contrib/v4" // Include third-party plugins (if enabled, see README)
)

// msgUnscopedQueries is the startup warning emitted exactly once when no authorizer is configured
const msgUnscopedQueries = "no authorizer configured, queries run unscoped; unscoped operation becomes opt-in with the next major version"

// serverCommand represents the server command
func serverCommand() (*cobra.Command, error) {
	serverCmd := &cobra.Command{
		Use:   "server",
		Short: "Run global-query in server mode",
		Long:  "Run global-query in server mode",
		RunE:  serverEntrypoint,
	}

	pflags := serverCmd.PersistentFlags()

	pflags.String(conf.ServerAddr, conf.DefaultServerAddr, "address to which the server binds")
	pflags.String(conf.ServerObservabilityAddr, "", "address (host:port or unix:/path) serving /debug/pprof without authentication; restrict access to it (empty = serve it on "+conf.ServerAddr+")")
	pflags.Duration(conf.ServerShutdownGracePeriod, conf.DefaultServerShutdownGracePeriod, "duration the server will wait during shutdown before forcing shutdown")
	pflags.StringSlice(conf.ServerCORSOrigins, nil, "allowed CORS origins for browser clients (empty = allow none; recommended in production: set to the frontend origin)")

	// authentication
	pflags.StringSlice(conf.APIAuthnKeys, nil, "API keys; once set, every API operation except health, readiness and info requires one as 'Authorization: Bearer <key>'. Rejected with "+conf.ProfilingEnabled+", which exposes the command line: use "+conf.APIAuthnKeysFile+" or "+envAPIAuthnKeys)
	pflags.String(conf.APIAuthnKeysFile, "", "file with one API key per line (# comments and blank lines skipped), merged with "+conf.APIAuthnKeys+"; read at startup only")

	// authorization
	pflags.String(conf.APIAuthzType, conf.DefaultAPIAuthzType, "authorizer scoping queries to the host IDs a caller may see (empty = none; queries run unscoped)")
	pflags.String(conf.APIAuthzConfig, "", "authorizer config file location")

	pflags.String(conf.OpenAPISpecOutfile, "", "write OpenAPI 3.0.3 spec to output file and exit")

	// telemetry
	pflags.Bool(conf.ProfilingEnabled, false, "enable profiling endpoints")

	err := viper.BindPFlags(pflags)
	if err != nil {
		return nil, err
	}

	return serverCmd, nil
}

// newAPIServer instantiates the plugins selected by the configuration and builds the API
// server from them. It listens on addr and, if configured, on the observability address
func newAPIServer(ctx context.Context, addr string) (*gqserver.Server, error) {
	logger := logging.FromContext(ctx)

	hostListResolvers, err := initResolvers(ctx)
	if err != nil {
		logger.Errorf("failed to prepare host resolver: %v", err)
		return nil, err
	}

	qlogger := logger.With("plugins", plugins.GetInitializer())
	qlogger.Debug("getting available plugins")

	// get the querier
	querier, err := initQuerier(ctx)
	if err != nil {
		qlogger.Errorf("failed to set up queriers: %v", err)
		return nil, err
	}

	// a querier keeping a registry lets the string resolver select sensors by hostname
	if registry, ok := querier.(distributed.QuerierRegistry); ok {
		hostListResolvers.Set(stringresolver.Type, stringresolver.NewResolver(true, stringresolver.WithRegistry(registry)))
	}

	authOpts, err := authOptions(ctx)
	if err != nil {
		return nil, err
	}

	opts := append([]server.Option{
		// Set the release mode of GIN depending on the log level
		server.WithDebugMode(
			logging.LevelFromString(viper.GetString(conf.LogLevel)) == logging.LevelDebug,
		),
		server.WithProfiling(viper.GetBool(conf.ProfilingEnabled)),
		server.WithObservabilityAddr(viper.GetString(conf.ServerObservabilityAddr)),
		server.WithTracing(viper.GetBool(tracing.TracingEnabledArg)),
		server.WithCORSOrigins(viper.GetStringSlice(conf.ServerCORSOrigins)...),
	}, authOpts...)

	return gqserver.New(addr, hostListResolvers, querier, opts...), nil
}

// authOptions returns the server options of the configured API keys and authorizer. They
// decide what the server enforces and the security its spec declares
func authOptions(ctx context.Context) ([]server.Option, error) {
	logger := logging.FromContext(ctx)

	authn, err := initAuthn()
	if err != nil {
		logger.Errorf("failed to set up API keys: %v", err)
		return nil, err
	}
	var opts []server.Option
	if len(authn.Keys) > 0 {
		opts = append(opts, server.WithKeys(authn.Keys...))
		logger.Info("API requires a key", "keys", len(authn.Keys))
	}

	// an authorizer handed to the server constructor wires middleware and runner
	// enforcement together. A typo in the type fails here and never leaves queries unscoped
	authorizer, err := initAuthorizer(ctx)
	if err != nil {
		logger.Errorf("failed to set up authorizer: %v", err)
		return nil, err
	}
	if authorizer == nil {
		logger.Warn(msgUnscopedQueries, "key", conf.APIAuthzType)
		return opts, nil
	}
	return append(opts, server.WithAuthorizer(authorizer)), nil
}

// envAPIAuthnKeys is the environment variable viper maps to conf.APIAuthnKeys
const envAPIAuthnKeys = "API_AUTHN_KEYS"

// errKeysFlagWithProfiling denotes API keys passed on the command line while profiling is enabled:
// the pprof cmdline endpoint serves the process arguments, keys included
var errKeysFlagWithProfiling = errors.New("--" + conf.APIAuthnKeys + " cannot be used with " + conf.ProfilingEnabled +
	", since /debug/pprof/cmdline exposes the command line: pass the keys with --" + conf.APIAuthnKeysFile + " or " + envAPIAuthnKeys)

func checkKeysFlagWithProfiling(cmd *cobra.Command) error {
	if viper.GetBool(conf.ProfilingEnabled) && cmd.Flags().Changed(conf.APIAuthnKeys) {
		return errKeysFlagWithProfiling
	}
	return nil
}

var (
	errObservabilityAddrIsAPI = errors.New(conf.ServerObservabilityAddr + " must differ from " + conf.ServerAddr)
	errObservabilityNothing   = errors.New(conf.ServerObservabilityAddr + " is set, but there is nothing to serve: enable " + conf.ProfilingEnabled)
)

// checkObservabilityAddr returns an error if the observability address is set but equals the
// API address, or if profiling, the only thing it serves, is off
func checkObservabilityAddr() error {
	addr := viper.GetString(conf.ServerObservabilityAddr)
	if addr == "" {
		return nil
	}
	if addr == viper.GetString(conf.ServerAddr) {
		return errObservabilityAddrIsAPI
	}
	if !viper.GetBool(conf.ProfilingEnabled) {
		return errObservabilityNothing
	}
	return nil
}

func serverEntrypoint(cmd *cobra.Command, _ []string) error {
	if err := checkKeysFlagWithProfiling(cmd); err != nil {
		return err
	}
	if err := checkObservabilityAddr(); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	defer stop()

	logger := logging.FromContext(ctx)

	// print OpenAPI spec and exit if output file is provided. The configured keys and
	// authorizer decide the security it declares
	openAPIfile := viper.GetString(conf.OpenAPISpecOutfile)
	if openAPIfile != "" {
		authOpts, err := authOptions(ctx)
		if err != nil {
			return err
		}
		return server.GenerateSpec(ctx, openAPIfile, gqserver.New("127.0.0.1:8146", nil, nil, authOpts...))
	}

	shutdownTracing, err := tracing.InitFromFlags(ctx)
	if err != nil {
		logger.With("error", err).Error("failed to set up tracing")
	}

	addr := viper.GetString(conf.ServerAddr)
	apiServer, err := newAPIServer(ctx, addr)
	if err != nil {
		return err
	}

	observabilityAddr := viper.GetString(conf.ServerObservabilityAddr)
	if addr != "" || observabilityAddr == "" {
		logger.With("addr", addr).Info("starting API server")
	}
	if observabilityAddr != "" {
		logger.With("addr", observabilityAddr).Info("starting observability server")
	}

	// initializing the server in a goroutine so that it won't block the graceful
	// shutdown handling below
	go func() {
		err = apiServer.Serve()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatalf("listen: %v", err)
		}
	}()

	// listen for the interrupt signal
	<-ctx.Done()

	// restore default behavior on the interrupt signal and notify user of shutdown.
	stop()
	logger.Info("shutting down server gracefully")

	// the context is used to inform the server it has ShutdownGracePeriod to wrap up the requests it is
	// currently handling
	ctx, cancel := context.WithTimeout(context.Background(), viper.GetDuration(conf.ServerShutdownGracePeriod))
	defer cancel()

	// shut down running resources, forcibly if need be
	err = apiServer.Shutdown(ctx)
	if err != nil {
		logger.With("error", err).Error("forced shut down of API server")
	}
	err = shutdownTracing(ctx)
	if err != nil {
		logger.With("error", err).Error("forced shut down of tracing")
	}

	logger.Info("shut down complete")
	return nil
}
