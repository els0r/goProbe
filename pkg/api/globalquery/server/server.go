// Package server provides the API server implementation for the global-query service
package server

import (
	"fmt"

	"github.com/els0r/goProbe/v4/cmd/global-query/pkg/conf"
	gqdistributed "github.com/els0r/goProbe/v4/cmd/global-query/pkg/distributed"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/api/server"
	"github.com/els0r/goProbe/v4/pkg/distributed"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/pkg/version"
)

// Server runs a global-query API server
type Server struct {
	hostListResolvers *hosts.ResolverMap
	querier           distributed.Querier

	*server.DefaultServer
}

// New creates a new global-query API server
func New(addr string, resolvers *hosts.ResolverMap, querier distributed.Querier, opts ...server.Option) *Server {
	server := &Server{
		hostListResolvers: resolvers,
		querier:           querier,
		DefaultServer:     server.NewDefault(conf.ServiceName, addr, opts...),
	}

	server.registerRoutes()

	return server
}

func (server *Server) registerRoutes() {
	var (
		middlewares api.QueryMiddlewares
		opts        []gqdistributed.QueryOption
	)

	// an authorizer always comes with runner enforcement: a query never runs unscoped
	// because a middleware was not attached. Authorization covers every query operation,
	// validation included, and runs before the rate limiter so that rejected requests never
	// consume the shared budget. Only running a query consumes it. Without an authorizer
	// queries run unscoped; the global-query command warns about that once at startup.
	// With keys as well, the server's key check runs first and owns `Authorization: Bearer`,
	// so the authorizer must take the caller's identity from elsewhere (e.g. a gateway header)
	if authorizer, ok := server.Authorizer(); ok {
		middlewares.Auth = append(middlewares.Auth, api.AuthorizationMiddleware(server.API(), authorizer))
		opts = append(opts, gqdistributed.WithScopeEnforcement())
	}

	maxConcurrentQueries, rateLimiter, enabled := server.QueryRateLimiter()
	if enabled {
		middlewares.Run = append(middlewares.Run, api.RateLimitMiddleware(rateLimiter))
	}

	if maxConcurrentQueries > 0 {
		sem := make(chan struct{}, maxConcurrentQueries)
		opts = append(opts, gqdistributed.WithMaxConcurrent(sem))
	}
	api.RegisterDistributedQueryAPI(server.API(),
		fmt.Sprintf("global-query/%s", version.Short()),
		gqdistributed.NewQueryRunner(server.hostListResolvers, server.querier, opts...),
		middlewares,
	)
}
