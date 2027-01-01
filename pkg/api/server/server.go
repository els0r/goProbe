// Package server builds the gin/huma HTTP server shared by goProbe and global-query and generates the OpenAPI spec.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humagin"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/distributed/authz"
	"github.com/els0r/goProbe/v4/pkg/goDB/info"
	"github.com/els0r/goProbe/v4/pkg/version"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"golang.org/x/time/rate"
)

const (

	// RuntimeIDHeaderKey denotes the header name / key that identifies the server runtime ID
	RuntimeIDHeaderKey = "X-GOPROBE-RUNTIME-ID"

	maxMultipartMemory = 32 << 20 // 32 MiB

	// SecuritySchemeBearer names the security scheme every operation requires unless it
	// declares `security: []`. The spec declares it only if keys or an authorizer are configured
	SecuritySchemeBearer = "bearer"

	securitySchemeBearerDescription = "One of the API keys configured with `api.authn.keys` or " +
		"`api.authn.keys_file`, if any. On global-query with an authorizer (`api.authz.type`): " +
		"the credential the authorizer verifies. With the `header` authorizer the scope comes " +
		"from a header the trusted gateway sets: send requests through that gateway, a Bearer " +
		"token entered here alone grants nothing."
)

// Option denotes a functional option fo a default server instance
type Option func(*DefaultServer)

// DefaultServer is the default API server, allowing middlewares and settings to be
// re-used across binaries serving an API
type DefaultServer struct {
	// keys are the API keys a request for a secured operation must present
	// (`Authorization: Bearer <key>`). Without keys, the API is open
	keys []string

	debug bool

	// corsOrigins holds the list of allowed CORS origins. An empty slice means
	// no origins are allowed (no Access-Control-Allow-Origin header is sent,
	// so browsers block cross-origin requests). Set explicit origins for
	// deployments that expose the API directly to browsers.
	corsOrigins []string

	// telemetry
	profiling                 bool
	metrics                   bool
	tracing                   bool
	disableRecursionDetection bool
	requestDurationBuckets    []float64
	metricsRegistry           *prometheus.Registry

	serviceName string // serviceName is the name of the program that serves the API, e.g. global-query
	addr        string

	// observabilityAddr is the address of the observability listener. If empty, the API router
	// serves the enabled observability routes
	observabilityAddr string

	// global rate limiting for queries
	queryRateLimiter       *rate.Limiter
	queryRateMaxConcurrent int

	// authorizer scopes queries to the host IDs a caller may see (nil: queries run unscoped)
	authorizer authz.Authorizer

	// endpoints are the addresses to serve. They are fixed once NewDefault returns, so that
	// Serve and Shutdown can run concurrently
	endpoints []endpoint

	router *gin.Engine
	api    huma.API
}

// endpoint is an address and the HTTP server answering on it
type endpoint struct {
	name string // name identifies the endpoint in errors
	addr string // addr is a host:port or a unix:/path socket
	srv  *http.Server
}

// WithDebugMode runs the gin server in debug mode (e.g. not setting the release mode)
func WithDebugMode(enabled bool) Option {
	return func(server *DefaultServer) {
		server.debug = enabled
	}
}

// WithProfiling enables the runtime profiling endpoints under /debug/pprof. The API listener
// serves them unless WithObservabilityAddr is set
func WithProfiling(enabled bool) Option {
	return func(server *DefaultServer) {
		server.profiling = enabled
	}
}

// WithMetrics enables the prometheus metrics of API requests and the /metrics endpoint. The API listener
// serves it unless WithObservabilityAddr is set. The request duration can be provided if they should differ
// from the default duration buckets
func WithMetrics(enabled bool, requestDurationBuckets ...float64) Option {
	return func(server *DefaultServer) {
		server.metrics = enabled
		server.requestDurationBuckets = requestDurationBuckets
	}
}

// WithMetricsRegistry sets a custom prometheus registry for the metrics endpoint.
// If not set, the telemetry/metrics middleware creates its own isolated registry.
func WithMetricsRegistry(reg *prometheus.Registry) Option {
	return func(server *DefaultServer) {
		server.metricsRegistry = reg
	}
}

// WithObservabilityAddr serves the enabled observability routes (/metrics and /debug/pprof) on
// a listener of their own and not on the API listener. addr takes the same forms as the API
// address (host:port or unix:/path). The listener has no middleware and no authentication: bind
// it to a restricted address. If the API address is empty, it is the only listener. An empty
// addr leaves the routes on the API listener
func WithObservabilityAddr(addr string) Option {
	return func(server *DefaultServer) {
		server.observabilityAddr = addr
	}
}

// WithTracing enables trace propagation
func WithTracing(enabled bool) Option {
	return func(server *DefaultServer) {
		server.tracing = enabled
	}
}

// WithQueryRateLimit enables a global rate limit for query calls
func WithQueryRateLimit(r rate.Limit, b, maxConcurrent int) Option {
	return func(server *DefaultServer) {
		server.queryRateMaxConcurrent = maxConcurrent
		if r > 0. {
			server.queryRateLimiter = rate.NewLimiter(r, b)
		}
	}
}

// WithAuthorizer scopes every query to the host IDs the authorizer grants the caller.
// Without it, queries run unscoped
func WithAuthorizer(authorizer authz.Authorizer) Option {
	return func(server *DefaultServer) {
		server.authorizer = authorizer
	}
}

// WithKeys requires every request for a secured operation to present one of keys as
// `Authorization: Bearer <key>` (`Authorization: digest <key>` is accepted as well). An
// operation is secured unless it declares `security: []`. The docs routes, /metrics and
// /debug/pprof are not operations and stay open. A blank key never matches: with blank keys
// only, the API is secured and every request for a secured operation is rejected. Without
// keys, no check is installed and, unless an authorizer is configured, the API is open and its
// spec declares no security
func WithKeys(keys ...string) Option {
	return func(server *DefaultServer) {
		server.keys = keys
	}
}

// WithNoRecursionDetection disables the query recursion detection
func WithNoRecursionDetection() Option {
	return func(server *DefaultServer) {
		server.disableRecursionDetection = true
	}
}

// WithCORSOrigins sets the allowed CORS origins. When no origins are supplied
// (the default), no CORS headers are sent and browsers will block cross-origin
// requests. Provide explicit frontend origin(s) for deployments that expose
// the API directly to browsers, e.g. "https://query.example.com".
func WithCORSOrigins(origins ...string) Option {
	return func(server *DefaultServer) {
		server.corsOrigins = origins
	}
}

// buildCORSMiddleware returns a CORS middleware configured from s.corsOrigins.
// When no origins are configured, it returns a no-op handler so that no
// Access-Control-Allow-Origin header is sent and browsers block cross-origin
// requests by default.
func (server *DefaultServer) buildCORSMiddleware() gin.HandlerFunc {
	if len(server.corsOrigins) == 0 {
		// No-op: without CORS headers the browser's same-origin policy blocks
		// cross-origin requests.
		return func(c *gin.Context) { c.Next() }
	}
	return cors.New(cors.Config{
		AllowOrigins: server.corsOrigins,
		AllowMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"},
		AllowHeaders: []string{"Origin", "Content-Length", "Content-Type", "Authorization"},
		MaxAge:       12 * time.Hour,
	})
}

// NewDefault creates a new API server
func NewDefault(serviceName, addr string, opts ...Option) *DefaultServer {
	s := &DefaultServer{
		addr: addr,
		// make sure that serviceName conforms to the prometheus naming convention. Exhaustive would be stripping
		// the serviceName off any characters that are not permitted
		serviceName: strings.ToLower(serviceName),
	}

	// Apply options before building the router so all settings (debug, corsOrigins,
	// etc.) are available when middlewares are wired up.
	for _, opt := range opts {
		opt(s)
	}

	// Set Gin release / debug mode according to debug flag (must happen _before_ call to gin.New())
	if !s.debug {
		gin.SetMode(gin.ReleaseMode)
	}
	router := gin.New()
	router.MaxMultipartMemory = maxMultipartMemory

	router.Use(gin.Recovery())
	router.Use(s.buildCORSMiddleware())

	s.router = router

	// get a documented API
	s.api = humagin.New(s.router, apiConfig(serviceName, s.secured()))

	// huma attaches the API middlewares to an operation when it is registered, so the key
	// check is installed before the first operation
	if len(s.keys) > 0 {
		s.api.UseMiddleware(api.APIKeyMiddleware(s.api, s.keys))
	}

	// register info routes before the gin middlewares so they are exempt from logging
	// and/or tracing
	s.registerInfoRoutes()

	s.registerMiddlewares()

	// without any address, the API is served on ":http" like http.Server.ListenAndServe does
	if s.addr != "" || s.observabilityAddr == "" {
		s.endpoints = append(s.endpoints, newEndpoint("API", s.addr, s.router.Handler()))
	}
	s.registerObservability()

	return s
}

// secured reports whether the API requires a credential: keys or an authorizer are configured
func (server *DefaultServer) secured() bool {
	return len(server.keys) > 0 || server.authorizer != nil
}

// apiConfig returns the huma configuration of the API. If secured, the spec declares the
// Bearer scheme and requires it, with a 401 response, for every operation that does not
// declare `security: []`. Otherwise the spec declares no security
func apiConfig(serviceName string, secured bool) huma.Config {
	cfg := huma.DefaultConfig(serviceName, version.Short())
	if !secured {
		return cfg
	}
	if cfg.Components.SecuritySchemes == nil {
		cfg.Components.SecuritySchemes = make(map[string]*huma.SecurityScheme)
	}
	cfg.Components.SecuritySchemes[SecuritySchemeBearer] = &huma.SecurityScheme{
		Type:        "http",
		Scheme:      "bearer",
		Description: securitySchemeBearerDescription,
	}
	cfg.Security = []map[string][]string{{SecuritySchemeBearer: {}}}
	cfg.OnAddOperation = append(cfg.OnAddOperation, declareUnauthorized)
	return cfg
}

// declareUnauthorized adds a 401 response to op if op inherits the document's security
// requirement and declares no 401 of its own. The response carries the content type and
// the ErrorModel schema huma declares for an operation's errors
func declareUnauthorized(oapi *huma.OpenAPI, op *huma.Operation) {
	if op.Security != nil {
		return
	}
	status := strconv.Itoa(http.StatusUnauthorized)
	if _, declared := op.Responses[status]; declared {
		return
	}

	exampleErr := huma.NewError(0, "")
	contentType := "application/json"
	if ctf, ok := exampleErr.(huma.ContentTypeFilter); ok {
		contentType = ctf.ContentType(contentType)
	}
	errType := reflect.TypeOf(exampleErr)
	for errType.Kind() == reflect.Pointer {
		errType = errType.Elem()
	}
	hint := errType.Name()
	if hint == "" {
		hint = "Error"
	}

	if op.Responses == nil {
		op.Responses = make(map[string]*huma.Response)
	}
	op.Responses[status] = &huma.Response{
		Description: http.StatusText(http.StatusUnauthorized),
		Content: map[string]*huma.MediaType{
			contentType: {Schema: oapi.Components.Schemas.Schema(errType, true, hint)},
		},
	}
}

// API returns the huma API server which is used to register and document endpoints
func (server *DefaultServer) API() huma.API {
	return server.api
}

// WriteOpenAPISpec writes the full OpenAPI spec to the writer w. It implements the
// OpenAPISpecWriter interface
func (server *DefaultServer) WriteOpenAPISpec(w io.Writer) error {
	b, err := server.api.OpenAPI().DowngradeYAML()
	if err != nil {
		return fmt.Errorf("failed to generate OpenAPI spec: %w", err)
	}
	_, err = w.Write(b)
	return err
}

// QueryRateLimiter returns the maximum number of concurrent queries and the global rate limiter,
// if enabled (if not it return nil and false)
func (server *DefaultServer) QueryRateLimiter() (int, *rate.Limiter, bool) {
	return server.queryRateMaxConcurrent, server.queryRateLimiter, server.queryRateLimiter != nil
}

// Authorizer returns the configured authorizer, if any
func (server *DefaultServer) Authorizer() (authz.Authorizer, bool) {
	return server.authorizer, server.authorizer != nil
}

func (server *DefaultServer) registerInfoRoutes() {
	huma.Register(server.api, server.open(api.GetHealthOperation()), api.GetHealthHandler())
	huma.Register(server.api, server.open(api.GetInfoOperation()), api.GetServiceInfoHandler(server.serviceName))
	huma.Register(server.api, server.open(api.GetReadyOperation()), api.GetReadyHandler())
}

// open returns op declared as needing no credential (`security: []`) if the API is secured.
// Otherwise op is returned unchanged: an open API declares no security at all
func (server *DefaultServer) open(op huma.Operation) huma.Operation {
	if server.secured() {
		op.Security = []map[string][]string{}
	}
	return op
}

func (server *DefaultServer) registerMiddlewares() {
	var middlewares []gin.HandlerFunc
	if server.tracing {
		middlewares = append(middlewares,
			otelgin.Middleware(server.serviceName, otelgin.WithFilter(
				// make sure the excluded endpoints don't get traced
				func(req *http.Request) bool {
					for _, path := range []string{
						api.InfoRoute, api.HealthRoute, api.ReadyRoute,
					} {
						// paths prefixed with /- should also be excluded. It's a convention pushed in prometheus projects and quite used in osag
						if req.URL.Path == path || req.URL.Path == "/-"+path {
							return false
						}
					}
					return true
				},
			)),
		)
	}

	middlewares = append(middlewares,
		api.TraceIDMiddleware(),
		api.RequestLoggingMiddleware(),
	)
	if !server.disableRecursionDetection {
		middlewares = append(middlewares, api.RecursionDetectorMiddleware(RuntimeIDHeaderKey, info.RuntimeID()))
	}

	server.router.Use(middlewares...)
}

const headerTimeout = 30 * time.Second

func newEndpoint(name, addr string, handler http.Handler) endpoint {
	return endpoint{
		name: name,
		addr: addr,
		srv: &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: headerTimeout,
		},
	}
}

// listen binds the address of the endpoint
func (e endpoint) listen() (net.Listener, error) {
	if socketFile := api.ExtractUnixSocket(e.addr); socketFile != "" {
		return net.Listen("unix", socketFile)
	}
	addr := e.addr
	if addr == "" {
		addr = ":http"
	}
	return net.Listen("tcp", addr)
}

// Serve serves the API and, if configured, the observability listener. It binds every address
// before serving any and blocks until one of the listeners fails or Shutdown is called. If one
// fails, the others are closed and its error is returned. After Shutdown, the error matches
// http.ErrServerClosed
func (server *DefaultServer) Serve() error {
	listeners, err := server.listen()
	if err != nil {
		return err
	}
	return server.serve(listeners)
}

// listen returns one listener per endpoint, in the same order. If an address cannot be bound,
// no listener is left open
func (server *DefaultServer) listen() ([]net.Listener, error) {
	listeners := make([]net.Listener, 0, len(server.endpoints))
	for _, e := range server.endpoints {
		listener, err := e.listen()
		if err != nil {
			err = fmt.Errorf("failed to open %s listener: %w", e.name, err)
			for _, open := range listeners {
				err = errors.Join(err, open.Close())
			}
			return nil, err
		}
		listeners = append(listeners, listener)
	}
	return listeners, nil
}

// serve serves every endpoint on its listener and returns the first result
func (server *DefaultServer) serve(listeners []net.Listener) error {
	errs := make(chan error, len(server.endpoints))
	for i, e := range server.endpoints {
		go func() {
			errs <- fmt.Errorf("%s listener: %w", e.name, e.srv.Serve(listeners[i]))
		}()
	}

	err := <-errs
	if errors.Is(err, http.ErrServerClosed) {
		// Shutdown is draining the requests in progress: closing a server would cut them off
		return err
	}

	for _, e := range server.endpoints {
		err = errors.Join(err, e.srv.Close())
	}
	// every server is closed, so the remaining ones return and have closed their listener.
	// Their http.ErrServerClosed is left out: callers take it for a regular shutdown
	for range len(server.endpoints) - 1 {
		if serr := <-errs; !errors.Is(serr, http.ErrServerClosed) {
			err = errors.Join(err, serr)
		}
	}
	return err
}

// Shutdown gracefully shuts down every listener. It may be called before or while Serve runs
func (server *DefaultServer) Shutdown(ctx context.Context) error {
	var err error
	for _, e := range server.endpoints {
		if serr := e.srv.Shutdown(ctx); serr != nil {
			err = errors.Join(err, fmt.Errorf("failed to shut down %s listener: %w", e.name, serr))
		}
	}
	return err
}
