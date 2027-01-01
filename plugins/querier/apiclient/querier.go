package apiclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"

	"log/slog"

	gqclient "github.com/els0r/goProbe/v4/pkg/api/globalquery/client"
	"github.com/els0r/goProbe/v4/pkg/api/goprobe/client"
	"github.com/els0r/goProbe/v4/pkg/distributed"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/pkg/goDB/info"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/els0r/goProbe/v4/plugins"
	"github.com/els0r/telemetry/logging"
	"gopkg.in/yaml.v3"
)

const (
	// Name is the name of the API Client Querier plugin
	Name = "api"
)

// ErrUnknownHostID denotes a querier config keyed by UNKNOWN, the host ID a sensor reports
// when it cannot determine its machine ID. It identifies no sensor
var ErrUnknownHostID = fmt.Errorf("%q is not a host ID: key the entry by the machine ID the sensor reports as host_id", info.UnknownID)

func init() {
	plugins.RegisterQuerier(Name, func(_ context.Context, cfgPath string) (distributed.Querier, error) {
		return New(cfgPath)
	})
}

// Entry is the registry entry of one sensor in the querier config, which is keyed by the
// sensor's host ID (its machine ID). Host is the sensor's hostname: a selector for the
// string resolver and a label for hosts_statuses, never an identity. The client settings
// keep the meaning they have for gpctl
type Entry struct {
	// Host is the sensor's hostname, named like the host attribute in query output
	Host string `json:"host,omitempty" yaml:"host,omitempty"`

	client.Config `yaml:",inline"`
}

// clientConfig returns the client settings of e. An entry without settings (a key
// without a value in the config) reaches the default address
func (e *Entry) clientConfig() *client.Config {
	if e == nil {
		return nil
	}

	return &e.Config
}

// APIClientQuerier implements an API-based querier, fulfilling the Querier interface. It
// is the registry of the sensors global-query knows: one entry per sensor, keyed by host ID.
// APIEndpoints must not change once the querier answers queries or hostname lookups
type APIClientQuerier struct {
	APIEndpoints  map[hosts.ID]*Entry `json:"endpoints" yaml:"endpoints"`
	MaxConcurrent int                 `json:"max_concurrent" yaml:"max_concurrent"`

	indexOnce  sync.Once
	byHostname map[string]hosts.Hosts
}

// one CPU can handle more than one client call at a time
var defaultMaxConcurrent = 2 * runtime.NumCPU()

// New instantiates a new goProbe API-based querier from the querier config at cfgPath.
// It uses the goprobe/client under the hood to run queries. The config is read once and
// never written back
func New(cfgPath string) (*APIClientQuerier, error) {
	f, err := os.Open(filepath.Clean(cfgPath))
	if err != nil {
		return nil, fmt.Errorf("failed to open config: %w", err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	entries, err := ReadConfig(f)
	if err != nil {
		return nil, err
	}

	if _, exists := entries[info.UnknownID]; exists {
		return nil, fmt.Errorf("invalid querier config key: %w", ErrUnknownHostID)
	}

	return &APIClientQuerier{
		APIEndpoints:  entries,
		MaxConcurrent: defaultMaxConcurrent,
	}, nil
}

// ReadConfig reads a querier config from r: a mapping of host IDs to entries. It validates
// the client settings of each entry and reads its key_file into its key
func ReadConfig(r io.Reader) (map[hosts.ID]*Entry, error) {
	entries := make(map[hosts.ID]*Entry)

	err := yaml.NewDecoder(r).Decode(&entries)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to read in config: %w", err)
	}

	for id, entry := range entries {
		if entry == nil {
			continue
		}

		if err := entry.Validate(); err != nil {
			return nil, fmt.Errorf("endpoint %s: %w", id, err)
		}

		if err := entry.LoadKeyFile(); err != nil {
			return nil, fmt.Errorf("endpoint %s: %w", id, err)
		}
	}

	return entries, nil
}

// HostIDsFor returns the host IDs registered with hostname, sorted. It implements
// distributed.QuerierRegistry
func (a *APIClientQuerier) HostIDsFor(hostname string) hosts.Hosts {
	a.indexOnce.Do(a.indexHostnames)
	return slices.Clone(a.byHostname[hostname])
}

// HostnameOf returns the hostname registered for host ID id and whether id is registered.
// It implements distributed.QuerierRegistry
func (a *APIClientQuerier) HostnameOf(id hosts.ID) (hostname string, registered bool) {
	entry, registered := a.APIEndpoints[id]
	if entry == nil {
		return "", registered
	}

	return entry.Host, true
}

func (a *APIClientQuerier) indexHostnames() {
	a.byHostname = make(map[string]hosts.Hosts)
	for id, entry := range a.APIEndpoints {
		if entry == nil || entry.Host == "" {
			continue
		}

		a.byHostname[entry.Host] = append(a.byHostname[entry.Host], id)
	}

	for _, ids := range a.byHostname {
		slices.Sort(ids)
	}
}

// SetMaxConcurrent guides how many hosts are contacted to run queries concurrently. In most cases,
// it's sufficient to set this to the amount of hosts available in configuration or the list of hosts
// queried
func (a *APIClientQuerier) SetMaxConcurrent(num int) *APIClientQuerier {
	a.MaxConcurrent = num
	return a
}

// createQueryWorkload prepares and executes the workload required to perform the query
func (a *APIClientQuerier) createQueryWorkload(_ context.Context, host string, args *query.Args, keepaliveChan chan struct{}) (*queryWorkload, error) {
	qw := &queryWorkload{
		Host: host,
		Args: args,
	}
	// create the api client runner by looking up the endpoint config for the given host
	entry, exists := a.APIEndpoints[host]
	if !exists {
		err := errors.New("couldn't find endpoint configuration for host")

		// inject an error runner so that the workload creation error is transported into the final
		// result
		qw.Runner = distributed.NewErrorRunner(err)
	} else {
		if args.KeepAlive > 0 {
			qw.Runner = gqclient.NewSSEFromConfig(entry.clientConfig(), keepaliveChan)
		} else {
			qw.Runner = client.NewFromConfig(entry.clientConfig())
		}
	}

	return qw, nil
}

// prepareQueries creates query workloads for all hosts in the host list and returns the channel it sends the
// workloads on
func (a *APIClientQuerier) prepareQueries(ctx context.Context, hostList hosts.Hosts, args *query.Args) (<-chan *queryWorkload, chan struct{}) {
	workloads := make(chan *queryWorkload)
	keepaliveChan := make(chan struct{}, 64)

	go func(ctx context.Context) {
		logger := logging.FromContext(ctx)

		for _, host := range hostList {
			wl, err := a.createQueryWorkload(ctx, string(host), args, keepaliveChan)
			if err != nil {
				logger.Error("failed to create workload", "host_id", host, "error", err)
			}
			workloads <- wl
		}
		close(workloads)
	}(ctx)

	return workloads, keepaliveChan
}

// AllHosts returns the host IDs of all sensors registered in the querier config
func (a *APIClientQuerier) AllHosts() (hostList hosts.Hosts, err error) {
	hostList = make(hosts.Hosts, 0, len(a.APIEndpoints))
	for host := range a.APIEndpoints {
		hostList = append(hostList, hosts.ID(host))
	}

	return
}

// Query takes query workloads from the internal workloads channel, runs them, and returns a channel from which
// the results can be read and a channel from which keepalive signals can be read. Each result is
// labelled with the host ID it was queried under. Entries are not compared by address or
// credential: a sensor registered under two host IDs is queried under both, and the query
// runner's verification accepts its answer only under the host ID it reports
func (a *APIClientQuerier) Query(ctx context.Context, hosts hosts.Hosts, args *query.Args) (<-chan *results.Result, <-chan struct{}) {
	out := make(chan *results.Result, a.MaxConcurrent)

	workloads, keepaliveChan := a.prepareQueries(ctx, hosts, args)

	// query pipeline setup
	// sets up a fan-out, fan-in query processing pipeline
	numRunners := len(hosts)
	if 0 < a.MaxConcurrent && a.MaxConcurrent < numRunners {
		numRunners = a.MaxConcurrent
	}

	logger := logging.FromContext(ctx).With("runners", numRunners)
	logger.Info("running queries")

	wg := new(sync.WaitGroup)
	wg.Add(numRunners)
	for i := 0; i < numRunners; i++ {
		go func(ctx context.Context) {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case wl, open := <-workloads:
					if !open {
						return
					}

					ctx := logging.WithFields(ctx, slog.String("host_id", wl.Host))

					qr, err := wl.Runner.Run(ctx, wl.Args)
					if err != nil {
						qr = results.New()
						qr.SetErr(err)
					}

					// label the result with the host ID it was queried under, replacing the
					// hostname the sensor reports
					qr.Hostname = wl.Host

					out <- qr
				}
			}
		}(ctx)
	}
	go func() {
		wg.Wait()
		close(out)
		if keepaliveChan != nil {
			close(keepaliveChan)
		}
	}()
	return out, keepaliveChan
}

// queryWorkload denotes an individual workload to perform a query on a remote host
type queryWorkload struct {
	Host hosts.ID // host ID the sensor is queried under

	Runner        query.Runner
	Args          *query.Args
	KeepaliveChan chan struct{}
}
