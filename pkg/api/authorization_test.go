package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/danielgtaylor/huma/v2/sse"
	"github.com/els0r/goProbe/v4/pkg/distributed/authz"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubScope is a Scope with a fixed principal that keeps every host ID
type stubScope struct{ principal string }

func (s stubScope) Principal() string { return s.principal }

func (stubScope) Filter(_ context.Context, hostIDs hosts.Hosts) (hosts.Hosts, error) {
	return hostIDs, nil
}

// stubAuthorizer answers every request with a preset scope or error
type stubAuthorizer struct {
	scope authz.Scope
	err   error
}

func (a stubAuthorizer) Authorize(_ context.Context, _ authz.Request) (authz.Scope, error) {
	return a.scope, a.err
}

// scopeRecordingRunner records the scope a query arrived with
type scopeRecordingRunner struct {
	calls      int
	principals []string
}

func (r *scopeRecordingRunner) record(ctx context.Context) {
	r.calls++
	if scope, ok := authz.ScopeFromContext(ctx); ok {
		r.principals = append(r.principals, scope.Principal())
	}
}

func (r *scopeRecordingRunner) Run(ctx context.Context, _ *query.Args) (*results.Result, error) {
	r.record(ctx)
	return results.New(), nil
}

func (r *scopeRecordingRunner) RunStreaming(ctx context.Context, _ *query.Args, _ sse.Sender) (*results.Result, error) {
	r.record(ctx)
	return results.New(), nil
}

func setupAuthorizedAPI(t *testing.T, authorizer authz.Authorizer, runner SSEQueryRunner) humatest.TestAPI {
	t.Helper()
	_, api := humatest.New(t)
	RegisterQueryAPI(api, "test", runner, QueryMiddlewares{Auth: huma.Middlewares{AuthorizationMiddleware(api, authorizer)}})
	return api
}

func distributedArgs() query.Args {
	return query.Args{Query: "sip", Ifaces: "eth0", Format: "json", QueryHosts: "hostA"}
}

func decodeProblem(t *testing.T, body []byte) huma.ErrorModel {
	t.Helper()
	var problem huma.ErrorModel
	require.NoError(t, json.Unmarshal(body, &problem))
	return problem
}

func TestAuthorization_RejectedRequest_StatusMapping(t *testing.T) {
	const secret = "ldap://provider: bind failed with secret detail"

	tests := []struct {
		name       string
		authorizer stubAuthorizer
		status     int
		detail     string
	}{
		{
			name:       "unauthenticated",
			authorizer: stubAuthorizer{err: fmt.Errorf("%s: %w", secret, authz.ErrUnauthenticated)},
			status:     http.StatusUnauthorized,
			detail:     "unauthenticated",
		},
		{
			name:       "forbidden",
			authorizer: stubAuthorizer{err: fmt.Errorf("%s: %w", secret, authz.ErrForbidden)},
			status:     http.StatusForbidden,
			detail:     "forbidden",
		},
		{
			name:       "no authorized hosts",
			authorizer: stubAuthorizer{err: fmt.Errorf("%s: %w", secret, authz.ErrNoAuthorizedHosts)},
			status:     http.StatusForbidden,
			detail:     "forbidden",
		},
		{
			name:       "authorizer failure",
			authorizer: stubAuthorizer{err: errors.New(secret)},
			status:     http.StatusServiceUnavailable,
			detail:     "authorization unavailable",
		},
		{
			name:       "authorizer returns neither scope nor error",
			authorizer: stubAuthorizer{},
			status:     http.StatusServiceUnavailable,
			detail:     "authorization unavailable",
		},
	}
	for _, tt := range tests {
		for _, route := range []string{QueryRoute, SSEQueryRoute} {
			t.Run(tt.name+" "+route, func(t *testing.T) {
				runner := &scopeRecordingRunner{}
				api := setupAuthorizedAPI(t, tt.authorizer, runner)

				resp := api.Post(route, distributedArgs())

				require.Equal(t, tt.status, resp.Code)
				problem := decodeProblem(t, resp.Body.Bytes())
				assert.Equal(t, tt.status, problem.Status)
				assert.Equal(t, tt.detail, problem.Detail)
				assert.NotContains(t, resp.Body.String(), "secret detail", "authorizer error text must not be returned")
				assert.Empty(t, resp.Header().Get("WWW-Authenticate"))
				assert.Zero(t, runner.calls, "runner must not be called")
			})
		}
	}
}

func TestAuthorization_AuthorizedRequest_RunnerObservesScope(t *testing.T) {
	for _, route := range []string{QueryRoute, SSEQueryRoute} {
		t.Run(route, func(t *testing.T) {
			runner := &scopeRecordingRunner{}
			api := setupAuthorizedAPI(t, stubAuthorizer{scope: stubScope{principal: "alice"}}, runner)

			resp := api.Post(route, distributedArgs())

			require.Equal(t, http.StatusOK, resp.Code)
			assert.Equal(t, []string{"alice"}, runner.principals)
		})
	}
}

func TestAuthorization_NoAuthorizer_RunnerSeesNoScope(t *testing.T) {
	runner := &scopeRecordingRunner{}
	_, api := humatest.New(t)
	RegisterQueryAPI(api, "test", runner, QueryMiddlewares{})

	resp := api.Post(QueryRoute, distributedArgs())

	require.Equal(t, http.StatusOK, resp.Code)
	assert.Equal(t, 1, runner.calls)
	assert.Empty(t, runner.principals)
}

func TestAuthorization_ValidationRoute_IsAuthorized(t *testing.T) {
	tests := []struct {
		name       string
		authorizer stubAuthorizer
		status     int
	}{
		{name: "rejected", authorizer: stubAuthorizer{err: authz.ErrUnauthenticated}, status: http.StatusUnauthorized},
		{name: "no authorized hosts", authorizer: stubAuthorizer{err: authz.ErrNoAuthorizedHosts}, status: http.StatusForbidden},
		{name: "authorized", authorizer: stubAuthorizer{scope: stubScope{principal: "alice"}}, status: http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name+" POST", func(t *testing.T) {
			api := setupAuthorizedAPI(t, tt.authorizer, &scopeRecordingRunner{})

			resp := api.Post(ValidationRoute, distributedArgs())

			assert.Equal(t, tt.status, resp.Code)
		})
		t.Run(tt.name+" GET", func(t *testing.T) {
			api := setupAuthorizedAPI(t, tt.authorizer, &scopeRecordingRunner{})

			resp := api.Get(ValidationRoute + "?query=sip&ifaces=eth0&format=json&query_hosts=hostA")

			assert.Equal(t, tt.status, resp.Code)
		})
	}
}

// recordingMiddleware appends name to calls each time it runs
func recordingMiddleware(name string, calls *[]string) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		*calls = append(*calls, name)
		next(ctx)
	}
}

// TestRegisterQueryAPI_MiddlewaresPerOperation pins that validation runs only the Auth
// middlewares and that the run operations run Auth before Run
func TestRegisterQueryAPI_MiddlewaresPerOperation(t *testing.T) {
	tests := []struct {
		name   string
		runner query.Runner
		method string
		route  string
		want   []string
	}{
		{name: "distributed validate POST", runner: &scopeRecordingRunner{}, method: http.MethodPost, route: ValidationRoute, want: []string{"auth"}},
		{name: "distributed validate GET", runner: &scopeRecordingRunner{}, method: http.MethodGet, route: ValidationRoute + "?query=sip&ifaces=eth0&format=json&query_hosts=hostA", want: []string{"auth"}},
		{name: "distributed run", runner: &scopeRecordingRunner{}, method: http.MethodPost, route: QueryRoute, want: []string{"auth", "run"}},
		{name: "distributed run SSE", runner: &scopeRecordingRunner{}, method: http.MethodPost, route: SSEQueryRoute, want: []string{"auth", "run"}},
		{name: "sensor validate POST", runner: plainRunner{}, method: http.MethodPost, route: ValidationRoute, want: []string{"auth"}},
		{name: "sensor validate GET", runner: plainRunner{}, method: http.MethodGet, route: ValidationRoute + "?query=sip&ifaces=eth0&format=json", want: []string{"auth"}},
		{name: "sensor run", runner: plainRunner{}, method: http.MethodPost, route: QueryRoute, want: []string{"auth", "run"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			_, api := humatest.New(t)
			RegisterQueryAPI(api, "test", tt.runner, QueryMiddlewares{
				Auth: huma.Middlewares{recordingMiddleware("auth", &calls)},
				Run:  huma.Middlewares{recordingMiddleware("run", &calls)},
			})

			var args []any
			if tt.method == http.MethodPost {
				args = append(args, distributedArgs())
			}
			resp := api.Do(tt.method, tt.route, args...)

			require.Less(t, resp.Code, http.StatusBadRequest, "body: %s", resp.Body.String())
			assert.Equal(t, tt.want, calls)
		})
	}
}

// plainRunner runs queries without streaming, like a sensor does
type plainRunner struct{}

func (plainRunner) Run(context.Context, *query.Args) (*results.Result, error) {
	return results.New(), nil
}

// TestAuthorization_SensorQueryRoutes_DeclareNoAuthorizationStatuses pins that only the
// distributed query routes are scoped: the sensor's query and validation operations declare
// none of the statuses
func TestAuthorization_SensorQueryRoutes_DeclareNoAuthorizationStatuses(t *testing.T) {
	_, api := humatest.New(t)
	RegisterQueryAPI(api, "test", plainRunner{}, QueryMiddlewares{})

	paths := api.OpenAPI().Paths
	tests := []struct {
		id string
		op *huma.Operation
	}{
		{id: "query-post-run", op: paths[QueryRoute].Post},
		{id: "query-post-validate", op: paths[ValidationRoute].Post},
		{id: "query-get-validate", op: paths[ValidationRoute].Get},
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			require.NotNil(t, tt.op)
			assert.Equal(t, tt.id, tt.op.OperationID)
			for _, status := range []string{"401", "403", "503"} {
				assert.NotContains(t, tt.op.Responses, status)
			}
		})
	}
}
