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

// authorizationErrors returns the statuses the authorization middleware answers with on the
// query operations of a distributed API (see AuthorizationMiddleware). Declared on those
// operations so that generated clients handle them. A fresh slice per call: huma appends to it
// on registration
func authorizationErrors() []int {
	return []int{
		http.StatusUnauthorized,
		http.StatusForbidden,
		http.StatusServiceUnavailable,
	}
}

// authorizationDescription is appended to the description of the query operations of a
// distributed API
const authorizationDescription = "When an authorizer is configured, the request is answered with 401 (unauthenticated), 403 (forbidden) or 503 (authorization unavailable) before the query is validated or run."

const validationDescription = "Validates query parameters (1) for integrity (2) attempting to prepare a query statement from them"

// QueryMiddlewares are the operation middlewares of the query API
type QueryMiddlewares struct {
	// Auth runs on every query operation, validation included
	Auth huma.Middlewares
	// Run runs after Auth on the operations that run a query
	Run huma.Middlewares
}

// run returns the middlewares of the operations that run a query
func (m QueryMiddlewares) run() huma.Middlewares {
	return slices.Concat(m.Auth, m.Run)
}

// RegisterQueryAPI registers all query related endpoints
func RegisterQueryAPI(a huma.API, caller string, querier query.Runner, middlewares QueryMiddlewares) {
	// register routes specific to distributed querying
	dqr, ok := querier.(SSEQueryRunner)
	if ok {
		registerDistributedQueryAPI(a, caller, dqr, middlewares)
		return
	}

	// validation
	huma.Register(a,
		huma.Operation{
			OperationID: "query-post-validate",
			Method:      http.MethodPost,
			Path:        ValidationRoute,
			Summary:     "Validate query parameters",
			Description: validationDescription,
			Middlewares: middlewares.Auth,
			Tags:        queryTags,
		},
		getBodyValidationHandler(),
	)
	huma.Register(a,
		huma.Operation{
			OperationID: "query-get-validate",
			Method:      http.MethodGet,
			Summary:     "Validate query parameters",
			Path:        ValidationRoute,
			Description: validationDescription,
			Middlewares: middlewares.Auth,
			Tags:        queryTags,
		},
		getParamsValidationHandler(),
	)

	// query running in case it isn't a distributed API (e.g. goProbe's query endpoint)
	huma.Register(a,
		huma.Operation{
			OperationID: "query-post-run",
			Method:      http.MethodPost,
			Path:        QueryRoute,
			Summary:     "Run query",
			Description: "Runs a query based on the parameters provided in the body",
			Middlewares: middlewares.run(),
			Tags:        queryTags,
		},
		getBodyQueryRunnerHandler(caller, querier),
	)
}

func registerDistributedQueryAPI(a huma.API, caller string, qr SSEQueryRunner, middlewares QueryMiddlewares) {
	distributedValidation := func(args *query.Args) error {
		if args.QueryHosts == "" {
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
		return nil
	}

	// validation
	huma.Register(a,
		huma.Operation{
			OperationID: "query-post-validate",
			Method:      http.MethodPost,
			Path:        ValidationRoute,
			Summary:     "Validate query parameters",
			Description: validationDescription + ". " + authorizationDescription,
			Middlewares: middlewares.Auth,
			Errors:      authorizationErrors(),
			Tags:        queryTags,
		},
		getBodyValidationHandler(distributedValidation),
	)
	huma.Register(a,
		huma.Operation{
			OperationID: "query-get-validate",
			Method:      http.MethodGet,
			Summary:     "Validate query parameters",
			Path:        ValidationRoute,
			Description: validationDescription + ". " + authorizationDescription,
			Middlewares: middlewares.Auth,
			Errors:      authorizationErrors(),
			Tags:        queryTags,
		},
		getParamsValidationHandler(distributedValidation),
	)

	// query running
	huma.Register(a,
		huma.Operation{
			OperationID: "query-post-run",
			Method:      http.MethodPost,
			Path:        QueryRoute,
			Summary:     "Run query",
			Description: "Runs a query based on the parameters provided in the body. " + authorizationDescription,
			Middlewares: middlewares.run(),
			Errors:      authorizationErrors(),
			Tags:        queryTags,
		},
		getBodyQueryRunnerHandler(caller, qr),
	)
	sse.Register(a,
		huma.Operation{
			OperationID: "query-post-run-sse",
			Method:      http.MethodPost,
			Path:        SSEQueryRoute,
			Summary:     "Run query with server sent events (SSE)",
			Description: `Runs a query based on the parameters provided in the body.

Pushes back partial results via SSE. Partial results will be truncated to the first 100 items to save bandwidth on larger queries.

The final result will honor the limit parameter passed in the query args.

` + authorizationDescription,
			Middlewares: middlewares.run(),
			Errors:      authorizationErrors(),
			Tags:        queryTags,
		},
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
