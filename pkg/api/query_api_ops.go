package api

import (
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/sse"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
)

var queryTags = []string{"Query"}

// runErrors returns the statuses of the operations that run a query regardless of
// authentication: 422 for an invalid query and 500 for a failed run. A fresh slice per call:
// huma appends to it on registration
func runErrors() []int {
	return []int{
		http.StatusUnprocessableEntity,
		http.StatusInternalServerError,
	}
}

// authorizerErrors returns the statuses the authorization middleware answers with on the query
// operations of a distributed API, beyond the 401 every secured operation declares (see
// AuthorizationMiddleware). Declared on those operations so that generated clients handle them.
// A fresh slice per call: huma appends to it on registration
func authorizerErrors() []int {
	return []int{
		http.StatusForbidden,
		http.StatusServiceUnavailable,
	}
}

// authorizationDescription is appended to the description of the query operations of a
// distributed API with an authorizer
const authorizationDescription = "The authorizer answers with 401 (unauthenticated), 403 (forbidden) or 503 (authorization unavailable) before the query is validated or run."

const validationDescription = "Validates query parameters (1) for integrity (2) attempting to prepare a query statement from them"

// QueryMiddlewares are the operation middlewares of a distributed query API
type QueryMiddlewares struct {
	// Auth holds the authorization middlewares. They run on every query operation, validation
	// included. If set, every query operation declares the statuses of the authorizer
	Auth huma.Middlewares
	// Run runs after Auth on the operations that run a query
	Run huma.Middlewares
}

// run returns the middlewares of the operations that run a query
func (m QueryMiddlewares) run() huma.Middlewares {
	return slices.Concat(m.Auth, m.Run)
}

// operation returns op with middlewares. If Auth is set, op declares the statuses of the
// authorizer and appends authorizationDescription to its description after sep. Operations
// that run a query declare runErrors in any case
func (m QueryMiddlewares) operation(op huma.Operation, sep string, middlewares huma.Middlewares) huma.Operation {
	op.Middlewares = middlewares
	if len(m.Auth) == 0 {
		return op
	}
	op.Description += sep + authorizationDescription
	op.Errors = append(op.Errors, authorizerErrors()...)
	return op
}

// RegisterQueryAPI registers the query endpoints of a sensor: validation, which needs no
// operation middlewares, and running a query, with middlewares (e.g. the rate limiter). The
// streaming route is registered if querier supports partial results
func RegisterQueryAPI(a huma.API, caller string, querier query.Runner, middlewares huma.Middlewares) {
	huma.Register(a, postValidateOperation(), getBodyValidationHandler())
	huma.Register(a, getValidateOperation(), getParamsValidationHandler())

	runOp := runOperation()
	runOp.Middlewares = middlewares
	huma.Register(a, runOp, getBodyQueryRunnerHandler(caller, querier))

	sqr, ok := querier.(SSEQueryRunner)
	if !ok {
		return
	}
	sseOp := sseOperation()
	sseOp.Middlewares = middlewares
	registerSSEQueryRoute(a, sseOp, caller, sqr)
}

// RegisterDistributedQueryAPI registers the query endpoints of a distributed API. Every
// operation runs the Auth middlewares and, if there are any, declares the statuses of the
// authorizer. Validation requires the query hosts. The operations running a query run the
// Run middlewares after Auth
func RegisterDistributedQueryAPI(a huma.API, caller string, qr SSEQueryRunner, middlewares QueryMiddlewares) {
	huma.Register(a,
		middlewares.operation(postValidateOperation(), ". ", middlewares.Auth),
		getBodyValidationHandler(distributedValidation),
	)
	huma.Register(a,
		middlewares.operation(getValidateOperation(), ". ", middlewares.Auth),
		getParamsValidationHandler(distributedValidation),
	)
	huma.Register(a,
		middlewares.operation(runOperation(), ". ", middlewares.run()),
		getBodyQueryRunnerHandler(caller, qr),
	)
	registerSSEQueryRoute(a, middlewares.operation(sseOperation(), "\n\n", middlewares.run()), caller, qr)
}

// distributedValidation rejects query args that name no hosts to query
func distributedValidation(args *query.Args) error {
	if args.QueryHosts != "" {
		return nil
	}
	return &huma.ErrorModel{
		Status: http.StatusUnprocessableEntity,
		Detail: "Incomplete distributed query parameters",
		Errors: []*huma.ErrorDetail{
			{
				Message:  "Empty host query",
				Location: "body.query_hosts",
				Value:    args.QueryHosts,
			},
		},
	}
}

func postValidateOperation() huma.Operation {
	return huma.Operation{
		OperationID: "query-post-validate",
		Method:      http.MethodPost,
		Path:        ValidationRoute,
		Summary:     "Validate query parameters",
		Description: validationDescription,
		Tags:        queryTags,
	}
}

func getValidateOperation() huma.Operation {
	return huma.Operation{
		OperationID: "query-get-validate",
		Method:      http.MethodGet,
		Path:        ValidationRoute,
		Summary:     "Validate query parameters",
		Description: validationDescription,
		Tags:        queryTags,
	}
}

func runOperation() huma.Operation {
	return huma.Operation{
		OperationID: "query-post-run",
		Method:      http.MethodPost,
		Path:        QueryRoute,
		Summary:     "Run query",
		Description: "Runs a query based on the parameters provided in the body",
		Tags:        queryTags,
		Errors:      runErrors(),
	}
}

func sseOperation() huma.Operation {
	return huma.Operation{
		OperationID: "query-post-run-sse",
		Method:      http.MethodPost,
		Path:        SSEQueryRoute,
		Summary:     "Run query with server sent events (SSE)",
		Description: `Runs a query based on the parameters provided in the body.

Pushes back partial results via SSE. Partial results will be truncated to the first 100 items to save bandwidth on larger queries.

The final result will honor the limit parameter passed in the query args.`,
		Tags:   queryTags,
		Errors: runErrors(),
	}
}

func registerSSEQueryRoute(a huma.API, op huma.Operation, caller string, qr SSEQueryRunner) {
	sse.Register(a, op,
		map[string]any{
			string(StreamEventQueryError):    &query.DetailError{},
			string(StreamEventPartialResult): &PartialResult{},
			string(StreamEventFinalResult):   &FinalResult{},
			string(StreamEventKeepalive):     &Keepalive{},
		},
		getSSEBodyQueryRunnerHandler(caller, qr),
	)
}

// StreamEventType describes the type of server sent event
type StreamEventType string

// Different event types that the query server sends
const (
	StreamEventQueryError    StreamEventType = "queryError"
	StreamEventPartialResult StreamEventType = "partialResult"
	StreamEventFinalResult   StreamEventType = "finalResult"
	StreamEventKeepalive     StreamEventType = "keepalive"
)

// ArgsInput stores the query args to be validated in the body
type ArgsInput struct {
	Body *query.Args
}

// ArgsParamsInput stores the query args to be validated in the query parameters
type ArgsParamsInput struct {
	// for get parameters
	query.Args
	query.DNSResolution
}

// QueryResultOutput stores the result of a query
type QueryResultOutput struct {
	Body *results.Result
}

// PartialResult represents an update to the results structure. It SHOULD only be used if the
// results.Result object will be further modified / aggregated. This data structure is relevant
// only in the context of SSE
type PartialResult struct{ *results.Result }

// FinalResult represents the result which is sent after all aggregation of partial results has
// completed. It SHOULD only be sent at the end of a streaming operation. This data structure is relevant
// only in the context of SSE
type FinalResult struct{ *results.Result }

// Keepalive represents an keeplive signal. This data structure is relevant
// only in the context of SSE
type Keepalive struct{}
