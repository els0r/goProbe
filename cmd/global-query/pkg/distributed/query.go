// Package distributed handles distributed queries across multiple hosts
package distributed

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/danielgtaylor/huma/v2/sse"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/distributed"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/els0r/goProbe/v4/pkg/types"
	"github.com/els0r/telemetry/logging"
	"github.com/els0r/telemetry/tracing"
	"github.com/fako1024/gotools/concurrency"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	// DefaultSemTimeout is the default / fallback amount of time to wait for acquisition
	// of a semaphore when performing concurrent queries
	DefaultSemTimeout = time.Second
	// maxLimitStreaming is the maximum number of results to return in a streaming query's partialResult
	maxLimitStreaming = 100
)

var errQuerierTypeAllNotSupported = errors.New("querier type does not support querying all hosts")

// QueryRunner denotes a query runner / executor, wrapping a Querier interface instance with
// other fields required to perform a distributed query
type QueryRunner struct {
	resolvers *hosts.ResolverMap
	querier   distributed.Querier
	sem       concurrency.Semaphore

	// enforceScope requires a scope on every query (see WithScopeEnforcement)
	enforceScope bool
}

// QueryOption configures the query runner
type QueryOption func(*QueryRunner)

// WithMaxConcurrent sets a maximum number of concurrent running queries
func WithMaxConcurrent(sem chan struct{}) QueryOption {
	return func(qr *QueryRunner) {
		qr.sem = sem
	}
}

// NewQueryRunner instantiates a new distributed query runner
func NewQueryRunner(resolvers *hosts.ResolverMap, querier distributed.Querier, opts ...QueryOption) (qr *QueryRunner) {
	qr = &QueryRunner{
		resolvers: resolvers,
		querier:   querier,
	}
	for _, opt := range opts {
		opt(qr)
	}
	return qr
}

// Run executes / runs the query and creates the final result structure
func (q *QueryRunner) Run(ctx context.Context, args *query.Args) (*results.Result, error) {
	ctx, span := tracing.Start(ctx, "(*distributed.QueryRunner).Run")
	defer span.End()

	return q.run(ctx, args, nil)
}

func (q *QueryRunner) RunStreaming(ctx context.Context, args *query.Args, send sse.Sender) (*results.Result, error) {
	ctx, span := tracing.Start(ctx, "(*distributed.QueryRunner).RunStreaming")
	defer span.End()

	return q.run(ctx, args, send)
}

// Run executes / runs the query and creates the final result structure
func (q *QueryRunner) run(ctx context.Context, args *query.Args, send sse.Sender) (*results.Result, error) {
	// use a copy of the arguments, since some fields are modified by the querier
	queryArgs := *args

	// a distributed query, by definition, requires a list of hosts to query
	if queryArgs.QueryHosts == "" {
		return nil, fmt.Errorf("couldn't prepare query: query for target hosts is empty")
	}
	queryArgs.QueryHosts = types.SanitizeQueryHosts(queryArgs.QueryHosts)

	// select hosts resolver based on query configuration. Will always fall back to the strings resolver in case none
	// is selected
	resolverType := "string"
	if queryArgs.QueryHostsResolverType != "" {
		resolverType = queryArgs.QueryHostsResolverType
	}
	hostsResolver, ok := q.resolvers.Get(resolverType)
	if !ok {
		return nil, fmt.Errorf("hosts resolver type %q not available", resolverType)
	}

	// the span carries the arguments without the requested host list of a scoped query
	tracedArgs := queryArgs
	tracedArgs.QueryHosts = q.tracedQueryHosts(ctx, queryArgs.QueryHosts)

	ctx, span := tracing.Start(ctx, "(*distributed.QueryRunner).run", trace.WithAttributes(attribute.String("args", tracedArgs.ToJSONString())))
	defer span.End()

	// sanitize the query attributes
	queryArgs.Query = types.SanitizeQueryType(queryArgs.Query)

	// check if the statement can be created
	stmt, err := queryArgs.Prepare()
	if err != nil {
		return nil, fmt.Errorf("failed to prepare query statement: %w", err)
	}

	// safeguards against loading too much data, as in, dumping whole
	// DBs via the network
	err = queryArgs.CheckUnboundedQueries()
	if err != nil {
		return nil, err
	}

	// resolve and scope the host list before taking a concurrency slot, so that a
	// rejected scoped query never waits for or holds one
	hostList, err := q.prepareHostList(ctx, hostsResolver, args.QueryHosts)
	if err != nil {
		return nil, err // prepareHostList() returns formatted error
	}

	smeDone, err := q.checkSemaphore(stmt)
	if err != nil {
		return &results.Result{
			Status: results.Status{
				Code:    types.StatusTooManyRequests,
				Message: "too many concurrent requests",
			},
		}, nil
	}
	defer smeDone()

	// log the query through the context logger, so that the line carries whatever the
	// request attached to it (the principal of a scoped query, the trace ID)
	logging.FromContext(ctx).With("hosts", hostList).Info("reading query results from querier")

	resChan, keepaliveChan := q.querier.Query(ctx, hostList, &queryArgs)
	if send != nil && queryArgs.KeepAlive > 0 {
		q.forwardKeepalives(ctx, keepaliveChan, send, queryArgs.KeepAlive)
	}

	finalResult := aggregateResults(ctx, stmt, hostList, q.registry(),
		resChan, send,
	)

	return finalResult, nil
}

// registry returns the registry of the querier, or nil if the querier does not keep one.
// It is optional: without it, results are verified all the same, but hosts_statuses entries
// carry no hostname and hostnames are not compared
func (q *QueryRunner) registry() distributed.QuerierRegistry {
	registry, ok := q.querier.(distributed.QuerierRegistry)
	if !ok {
		return nil
	}

	return registry
}

// prepareHostList resolves queryHosts (including the ANY selector) and narrows the result
// with the query's scope. Both happen within the host-list span, which carries the principal
// of a scoped query, whether or not resolution and narrowing succeed
func (q *QueryRunner) prepareHostList(ctx context.Context, resolver hosts.Resolver, queryHosts string) (hosts.Hosts, error) {
	ctx, span := tracing.Start(ctx, "(*distributed.QueryRunner).prepareHostList", trace.WithAttributes(attribute.String("hosts", q.tracedQueryHosts(ctx, queryHosts))))
	defer span.End()

	// set before resolution, so that the span of a query failing there carries it too
	q.setSpanPrincipal(ctx, span)

	hostList, err := q.resolveHostList(ctx, resolver, queryHosts)
	if err != nil {
		return nil, err
	}

	hostList, err = q.applyScope(ctx, hostList)
	if err != nil {
		return nil, err
	}

	// each host ID is queried once: its status and its rows are its own
	return dedupe(hostList), nil
}

func (q *QueryRunner) resolveHostList(ctx context.Context, resolver hosts.Resolver, queryHosts string) (hostList hosts.Hosts, err error) {
	// Handle ANY (all hosts) case
	if types.IsAnySelector(queryHosts) {
		querierAnyable, ok := q.querier.(distributed.QuerierAnyable)
		if !ok {
			return nil, errQuerierTypeAllNotSupported
		}
		if hostList, err = querierAnyable.AllHosts(); err != nil {
			return nil, fmt.Errorf("failed to extract list of all hosts: %w", err)
		}

		return hostList, nil
	}

	// Default handling via resolver
	if hostList, err = resolver.Resolve(ctx, queryHosts); err != nil {
		err = fmt.Errorf("failed to resolve host list: %w", err)
		return nil, err
	}

	return hostList, nil
}

func (q *QueryRunner) checkSemaphore(stmt *query.Statement) (func(), error) {
	if q.sem == nil {
		return func() {}, nil
	}

	// Create a timeout context for waiting up to one keepalive interval
	semTimeout := DefaultSemTimeout
	if stmt.KeepAliveDuration > 0 {
		semTimeout = stmt.KeepAliveDuration
	}

	return q.sem.TryAddFor(semTimeout)
}

func (*QueryRunner) forwardKeepalives(ctx context.Context, keepaliveChan <-chan struct{}, send sse.Sender, keepaliveInterval time.Duration) {
	logger := logging.FromContext(ctx).With("keepalive_interval", keepaliveInterval)
	go func() {
		lastKeepalive := time.Now()
		for range keepaliveChan {
			// assess time since last keepalive emission and act accordingly
			if time.Since(lastKeepalive) > keepaliveInterval {
				lastKeepalive = time.Now()
				err := api.OnKeepalive(send)
				if err != nil {
					logger.With("error", err).Error("failed to handle keepalive event")
				}
			}
		}
	}()
}

// aggregateResults takes finished query results from the queryResults channel, verifies them against
// the host IDs in hostList and aggregates the accepted ones by merging the rows and summaries. The
// final result's hosts_statuses are written here: one entry per queried host ID, whatever the
// sensors send
func aggregateResults(ctx context.Context, stmt *query.Statement, hostList hosts.Hosts, registry distributed.QuerierRegistry, queryResults <-chan *results.Result, send sse.Sender) (finalResult *results.Result) {
	ctx, span := tracing.Start(ctx, "aggregateResults")
	defer span.End()

	// aggregation
	finalResult = results.New()
	finalResult.Start()

	agg := newAggregator(stmt, hostList, registry, finalResult, send)

	defer func() {
		agg.markUnanswered()
		finalizeResult(ctx, finalResult, stmt, agg.rowMap, stmt.NumResults) // fully honors the limit
		results.PutRowsMap(agg.rowMap)
	}()

	for {
		select {
		case <-ctx.Done():
			return finalResult
		case qr, open := <-queryResults:
			if !open {
				return finalResult
			}

			agg.add(ctx, qr)
		}
	}
}

// errNoResult is the status message of a queried host ID no result arrived for
var errNoResult = errors.New("no result received")

// aggregator merges verified per-sensor results into a final result
type aggregator struct {
	registry    distributed.QuerierRegistry // nil if the querier keeps none
	stmt        *query.Statement
	send        sse.Sender
	finalResult *results.Result
	rowMap      results.RowsMap
	ifaceMap    map[string]struct{}

	// queried holds the host IDs of the query and whether a result was accepted for them
	queried map[hosts.ID]bool
}

func newAggregator(stmt *query.Statement, hostList hosts.Hosts, registry distributed.QuerierRegistry, finalResult *results.Result, send sse.Sender) *aggregator {
	queried := make(map[hosts.ID]bool, len(hostList))
	for _, id := range hostList {
		queried[id] = false
	}

	return &aggregator{
		registry:    registry,
		stmt:        stmt,
		send:        send,
		finalResult: finalResult,
		rowMap:      results.GetRowsMap(),
		ifaceMap:    make(map[string]struct{}),
		queried:     queried,
	}
}

// registeredHost returns the hostname registered for host ID id, if any
func (a *aggregator) registeredHost(id hosts.ID) string {
	if a.registry == nil {
		return ""
	}

	hostname, registered := a.registry.HostnameOf(id)
	if !registered {
		return ""
	}

	return hostname
}

// setStatus records the status of host ID id, labelled with its registered hostname
func (a *aggregator) setStatus(id hosts.ID, code types.Status, message string) {
	a.finalResult.HostsStatuses[id] = results.Status{
		Code:    code,
		Message: message,
		Host:    a.registeredHost(id),
	}
}

// markUnanswered records an error for every queried host ID without a result
func (a *aggregator) markUnanswered() {
	for id, answered := range a.queried {
		if _, hasStatus := a.finalResult.HostsStatuses[id]; answered || hasStatus {
			continue
		}

		a.setStatus(id, types.StatusError, errNoResult.Error())
	}
}

func (a *aggregator) add(ctx context.Context, qr *results.Result) {
	// despite its name, the Hostname field of a querier's result holds the host ID the sensor
	// was queried under (see distributed.Querier). The hostname the sensor reports is only in
	// the labels of its rows
	id := hosts.ID(qr.Hostname)
	logger := logging.FromContext(ctx).With("host_id", id)

	// a result for a host ID that was not queried, or for one already answered, is not
	// part of this query
	answered, queried := a.queried[id]
	if !queried || answered {
		logger.Error("discarding result for a host ID that was not queried or already answered")
		return
	}

	a.queried[id] = true

	if qr.Err() != nil {
		// unwrap the error if it's possible
		uerr := errors.Unwrap(qr.Err())
		if uerr == nil {
			uerr = qr.Err()
		}

		a.setStatus(id, types.StatusError, uerr.Error())

		logger.Error("query failed", "error", qr.Err())
		return
	}

	// a sensor that did not run the query has not answered it: its data is missing from the
	// result, which an empty status would hide
	if err := qr.RejectionErr(); err != nil {
		a.setStatus(id, types.StatusError, err.Error())

		logger.Error("query rejected by sensor", "error", err)

		return
	}

	// a sensor answering under a host ID other than its own contributes nothing: neither
	// its rows nor its totals
	reportedHost, err := verifyRows(id, qr.Rows)
	if err != nil {
		a.setStatus(id, types.StatusError, err.Error())

		logger.Error("dropping result", "error", err)

		return
	}

	if registered := a.registeredHost(id); registered != "" && reportedHost != "" && registered != reportedHost {
		logger.Warn("sensor reports a hostname other than the one registered for its host ID",
			"registered_host", registered, "reported_host", reportedHost,
		)
	}

	code, message := resultStatus(qr)
	a.setStatus(id, code, message)
	a.merge(ctx, qr)
}

// resultStatus returns the status of an accepted result: ok if it has rows, otherwise the
// empty or missing data status the sensor sent
func resultStatus(qr *results.Result) (types.Status, string) {
	if len(qr.Rows) > 0 {
		return types.StatusOK, ""
	}

	if qr.Status.Code == types.StatusEmpty || qr.Status.Code == types.StatusMissingData {
		return qr.Status.Code, qr.Status.Message
	}

	return types.StatusEmpty, results.ErrorNoResults.Error()
}

// verifyRows checks that every row carries host ID id and returns the hostname the rows
// report. A result without rows passes
func verifyRows(id hosts.ID, rows results.Rows) (reportedHost string, err error) {
	if len(rows) == 0 {
		return "", nil
	}

	reported := rows[0].Labels.HostID
	for _, row := range rows[1:] {
		if row.Labels.HostID != reported {
			return "", fmt.Errorf("sensor reports mixed host IDs %q and %q, queried as %q: the result is dropped", reported, row.Labels.HostID, id)
		}
	}

	switch reported {
	case id:
		return rows[0].Labels.Hostname, nil
	case "":
		return "", fmt.Errorf("sensor reports no host ID, queried as %q: the result is dropped", id)
	default:
		return "", fmt.Errorf("sensor reports host ID %q, queried as %q: key its querier config entry by %q", reported, id, reported)
	}
}

// merge adds the rows and summary of an accepted result to the final result
func (a *aggregator) merge(ctx context.Context, res *results.Result) {
	finalResult := a.finalResult

	// merges the traffic data
	merged := a.rowMap.MergeRows(res.Rows)

	// merges the metadata
	for _, iface := range res.Summary.Interfaces {
		a.ifaceMap[iface] = struct{}{}
	}

	var ifaces = make([]string, 0, len(a.ifaceMap))
	for iface := range a.ifaceMap {
		ifaces = append(ifaces, iface)
	}

	finalResult.Summary.Interfaces = ifaces

	finalResult.Query = res.Query
	finalResult.Summary.First = res.Summary.First
	finalResult.Summary.Last = res.Summary.Last
	finalResult.Summary.Totals.Add(res.Summary.Totals)
	finalResult.Summary.Stats.Add(res.Summary.Stats)

	// take the total from the query result. Since there may be overlap between the queries of two
	// different systems, the overlap has to be deducted from the total
	finalResult.Summary.Hits.Total += res.Summary.Hits.Total - merged

	if a.send == nil {
		return
	}

	// for streaming, partial results must already include the current "final" state
	finalizeResult(ctx, finalResult, a.stmt, a.rowMap, maxLimitStreaming) // caps the limit if it exceeds maxLimitStreaming

	// if SSE callback is provided, run it
	err := api.OnResult(finalResult, a.send)
	if err != nil {
		logging.FromContext(ctx).With("error", err).Error("failed to call results callback")
	}
}

func finalizeResult(ctx context.Context, res *results.Result, stmt *query.Statement, rowMap results.RowsMap, limitUpperBound uint64) {
	defer res.End()
	if len(rowMap) == 0 {
		return
	}

	// assign the rows to the result
	res.Rows = rowMap.ToRowsSortedTo(res.Rows, results.By(stmt.SortBy, stmt.Direction, stmt.SortAscending))

	err := stmt.PostProcess(ctx, res)
	if err != nil {
		logging.FromContext(ctx).With("error", err).Error("failed to post-process query results")
	}

	limit := min(stmt.NumResults, limitUpperBound)

	// truncate by limit
	if limit < uint64(len(res.Rows)) {
		res.Rows = res.Rows[:limit]
	}
}
