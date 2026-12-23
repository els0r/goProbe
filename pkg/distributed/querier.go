package distributed

import (
	"context"

	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
)

// Querier provides a general interface for all query executors
type Querier interface {
	// Query runs the distributed query on the provided hosts and returns a channel from
	// which the results can be read. In addition, keepalives are sent via a second channel.
	// It is the responsibility of the implementing type to close the channels.
	// This may become a requirement through the interface definitions in future versions.
	//
	// Every result is labelled with the host ID it was queried under: its Hostname field
	// holds that host ID, whatever the sensor reports. Each row of a result carries the
	// host ID of the sensor that produced it in Labels.HostID; the query runner drops a
	// result whose rows carry a host ID other than the one it was queried under. A querier
	// whose rows do not come from a sensor sets Labels.HostID to the host ID it queried
	Query(ctx context.Context, queryHosts hosts.Hosts, args *query.Args) (<-chan *results.Result, <-chan struct{})
}

// QuerierAnyable extends a "common" Querier with the support to retrieve a list of all hosts / targets
// available to the Querier
type QuerierAnyable interface {
	// AllHosts returns a list of all hosts / targets available to the Querier
	AllHosts() (hosts.Hosts, error)
}

// QuerierRegistry extends a "common" Querier whose configuration registers a hostname
// next to the host ID of a sensor. The hostname is a selector and a label, never an
// identity: it need not be unique, and it may differ from the one a sensor reports
type QuerierRegistry interface {
	// HostIDsFor returns the host IDs registered with hostname, sorted. It returns none
	// for a hostname no entry is registered with
	HostIDsFor(hostname string) hosts.Hosts

	// HostnameOf returns the hostname registered for host ID id and whether id is
	// registered at all. A registered host ID may come without a hostname
	HostnameOf(id hosts.ID) (hostname string, registered bool)
}

// ErrorRunner is used to propagate an error all the way to the aggregation routine
type ErrorRunner struct {
	err error
}

// NewErrorRunner creates a new error runner
func NewErrorRunner(err error) *ErrorRunner {
	return &ErrorRunner{err: err}
}

// Run doesn't execute anything but returns the error that was passed to the constructor
func (e *ErrorRunner) Run(_ context.Context, _ *query.Args) (*results.Result, error) {
	return nil, e.err
}
