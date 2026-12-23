package stringresolver

import (
	"context"
	"sort"
	"strings"

	"github.com/els0r/goProbe/v4/pkg/distributed"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/plugins"
)

// Type is the identifier of the string resolver
const Type = "string"

// Resolver is a resolver for string-based host queries
type Resolver struct {
	registry distributed.QuerierRegistry
	sorted   bool
}

// Option configures the string resolver
type Option func(*Resolver)

// WithRegistry makes the resolver select sensors by hostname: a token in the query that
// is not a registered host ID but a hostname registered in registry resolves to the host
// IDs registered with it
func WithRegistry(registry distributed.QuerierRegistry) Option {
	return func(r *Resolver) {
		r.registry = registry
	}
}

// NewResolver creates a new string resolver
func NewResolver(sorted bool, opts ...Option) *Resolver {
	r := &Resolver{sorted: sorted}
	for _, opt := range opts {
		opt(r)
	}

	return r
}

// Resolve accepts a comma-separated list of hosts and returns the host IDs they denote,
// deduplicated and, if configured, sorted. A token is taken as a host ID if it is a
// registered one; otherwise a hostname of the registry resolves to the host IDs registered
// with it; a token that is neither is passed on as a host ID. Without a registry every
// token is a host ID
func (r *Resolver) Resolve(_ context.Context, query string) (hostList hosts.Hosts, err error) {
	var hostMap = make(map[hosts.ID]struct{})
	for _, h := range strings.Split(strings.TrimSpace(query), ",") {
		token := strings.TrimSpace(h)
		if token == "" {
			continue
		}

		for _, id := range r.hostIDs(token) {
			hostMap[id] = struct{}{}
		}
	}

	hostList = make(hosts.Hosts, 0, len(hostMap))
	for k := range hostMap {
		hostList = append(hostList, k)
	}
	if r.sorted {
		sort.Strings(hostList)
	}
	return hostList, nil
}

// hostIDs returns the host IDs token denotes
func (r *Resolver) hostIDs(token string) hosts.Hosts {
	if r.registry == nil {
		return hosts.Hosts{token}
	}

	if _, registered := r.registry.HostnameOf(token); registered {
		return hosts.Hosts{token}
	}

	if ids := r.registry.HostIDsFor(token); len(ids) > 0 {
		return ids
	}

	return hosts.Hosts{token}
}

func init() {
	plugins.RegisterResolver(Type, func(_ context.Context, _ string) (hosts.Resolver, error) {
		return NewResolver(true), nil
	})
}
