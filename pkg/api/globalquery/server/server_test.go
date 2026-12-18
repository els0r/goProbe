package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/els0r/goProbe/v4/internal/spectest"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/api/server"
	"github.com/els0r/goProbe/v4/pkg/distributed/authz"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func TestGenerateOpenAPISpec(t *testing.T) {
	buf := &bytes.Buffer{}
	s := New("localhost:8146", nil, nil)

	err := s.WriteOpenAPISpec(buf)
	require.Nil(t, err)
}

const testKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// queryOperationIDs are the operations RegisterDistributedQueryAPI registers
var queryOperationIDs = []string{"query-post-run", "query-post-run-sse", "query-post-validate", "query-get-validate"}

// TestGenerateOpenAPISpec_DeclaresSecurity pins the security the spec declares: none without
// keys or authorizer. With either, the query operations inherit the document's Bearer
// requirement and only the info operations are declared open. The query operations always
// declare 422 and 500; only an authorizer adds 403 and 503
func TestGenerateOpenAPISpec_DeclaresSecurity(t *testing.T) {
	tests := []struct {
		name       string
		opts       []server.Option
		secured    bool
		authorizer bool
	}{
		{name: "without keys or authorizer"},
		{name: "with keys", opts: []server.Option{server.WithKeys(testKey)}, secured: true},
		{name: "with authorizer", opts: []server.Option{server.WithAuthorizer(rejectingAuthorizer{})}, secured: true, authorizer: true},
		{
			name:    "with keys and authorizer",
			opts:    []server.Option{server.WithKeys(testKey), server.WithAuthorizer(rejectingAuthorizer{})},
			secured: true, authorizer: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oapi := New("localhost:8146", nil, nil, tt.opts...).API().OpenAPI()
			ops := spectest.Operations(t, oapi)

			if tt.secured {
				spectest.AssertSecurity(t, oapi)
			} else {
				spectest.AssertNoSecurity(t, oapi)
			}
			for _, id := range queryOperationIDs {
				require.Contains(t, ops, id)
				if id == "query-post-run" || id == "query-post-run-sse" {
					assert.Contains(t, ops[id].Responses, "422", id)
					assert.Contains(t, ops[id].Responses, "500", id)
				}
				if tt.authorizer {
					assertAuthorizationStatuses(t, ops[id])
					continue
				}
				assert.NotContains(t, ops[id].Responses, "403", id)
				assert.NotContains(t, ops[id].Responses, "503", id)
			}
		})
	}
}

// assertAuthorizationStatuses asserts that op declares every status the authorizer may answer
// with, each as huma declares an operation's errors
func assertAuthorizationStatuses(t *testing.T, op *huma.Operation) {
	t.Helper()
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable} {
		resp, ok := op.Responses[strconv.Itoa(status)]
		require.True(t, ok, "operation %s: status %d not declared", op.OperationID, status)
		assert.Equal(t, http.StatusText(status), resp.Description)
		require.Len(t, resp.Content, 1)
		require.Contains(t, resp.Content, "application/problem+json")
		assert.Equal(t, spectest.ErrorModelRef, resp.Content["application/problem+json"].Schema.Ref)
	}
}

// listResolver resolves every query to a fixed host list
type listResolver struct{ out hosts.Hosts }

func (r listResolver) Resolve(_ context.Context, _ string) (hosts.Hosts, error) { return r.out, nil }

// recordingQuerier records the host IDs it is asked to query and answers nothing
type recordingQuerier struct{ queried chan hosts.Hosts }

func (q *recordingQuerier) Query(_ context.Context, queryHosts hosts.Hosts, _ *query.Args) (<-chan *results.Result, <-chan struct{}) {
	q.queried <- queryHosts
	rc := make(chan *results.Result)
	close(rc)
	kc := make(chan struct{})
	close(kc)
	return rc, kc
}

// principalScope keeps the host IDs listed for the principal
type principalScope struct {
	principal string
	allowed   hosts.Hosts
}

func (s principalScope) Principal() string { return s.principal }

func (s principalScope) Filter(_ context.Context, hostIDs hosts.Hosts) (out hosts.Hosts, err error) {
	for _, id := range hostIDs {
		for _, allowed := range s.allowed {
			if id == allowed {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

// headerAuthorizer is a test authorizer that takes the principal from a request header
type headerAuthorizer struct{ scopes map[string]hosts.Hosts }

func (a headerAuthorizer) Authorize(_ context.Context, req authz.Request) (authz.Scope, error) {
	principal := req.Header("X-Test-Principal")
	if principal == "" {
		return nil, authz.ErrUnauthenticated
	}
	allowed, ok := a.scopes[principal]
	if !ok {
		return nil, authz.ErrForbidden
	}
	return principalScope{principal: principal, allowed: allowed}, nil
}

// startServer serves a global-query API on a unix socket and returns a client for it
func startServer(t *testing.T, querier *recordingQuerier, opts ...server.Option) *http.Client {
	t.Helper()

	dir, err := os.MkdirTemp("", "gq")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s.sock")

	resolvers := hosts.NewResolverMap()
	resolvers.Set("string", listResolver{out: hosts.Hosts{"h1", "h2", "h3"}})

	srv := New("unix:"+socket, resolvers, querier, opts...)
	go func() {
		if err := srv.Serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve: %v", err)
		}
	}()
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })

	require.Eventually(t, func() bool {
		conn, err := net.Dial("unix", socket)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	}, 5*time.Second, 10*time.Millisecond)

	return &http.Client{Transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return net.Dial("unix", socket)
		},
	}}
}

// response is a fully read HTTP response
type response struct {
	status      int
	contentType string
	body        []byte
}

// sseEvent is one frame of an event stream
type sseEvent struct {
	event string
	data  string
}

// parseSSE splits an event-stream body into its frames (blank-line separated, one
// "event:" and one "data:" line each)
func parseSSE(body []byte) (events []sseEvent) {
	for _, frame := range strings.Split(strings.TrimSpace(string(body)), "\n\n") {
		var ev sseEvent
		for _, line := range strings.Split(frame, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			}
		}
		events = append(events, ev)
	}
	return events
}

// doRequest sends one request to the server behind client and returns the status and the
// fully read body. The body is drained and closed here so that no half-read keep-alive
// connection outlives the test and stalls the server shutdown. A non-empty principal is
// sent in the header the test authorizer reads
func doRequest(t *testing.T, client *http.Client, method, route string, body []byte, principal string) response {
	t.Helper()
	req, err := http.NewRequest(method, "http://unix"+route, bytes.NewReader(body))
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if principal != "" {
		req.Header.Set("X-Test-Principal", principal)
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { assert.NoError(t, resp.Body.Close()) }()
	payload, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return response{status: resp.StatusCode, contentType: resp.Header.Get("Content-Type"), body: payload}
}

func postQuery(t *testing.T, client *http.Client, principal string) response {
	t.Helper()
	return postQueryTo(t, client, api.QueryRoute, principal)
}

func postQueryTo(t *testing.T, client *http.Client, route, principal string) response {
	t.Helper()
	body, err := json.Marshal(query.Args{Query: "sip", Ifaces: "eth0", Format: "json", QueryHosts: "h1,h2,h3"})
	require.NoError(t, err)
	return doRequest(t, client, http.MethodPost, route, body, principal)
}

func receiveQueried(t *testing.T, querier *recordingQuerier) hosts.Hosts {
	t.Helper()
	select {
	case queried := <-querier.queried:
		return queried
	case <-time.After(5 * time.Second):
		t.Fatal("querier was not called")
		return nil
	}
}

func TestServer_WithAuthorizer_ScopesQueries(t *testing.T) {
	querier := &recordingQuerier{queried: make(chan hosts.Hosts, 1)}
	authorizer := headerAuthorizer{scopes: map[string]hosts.Hosts{
		"alice": {"h2"},
		"bob":   {"elsewhere"},
	}}
	client := startServer(t, querier, server.WithAuthorizer(authorizer))

	t.Run("scoped principal reaches only hosts in scope", func(t *testing.T) {
		resp := postQuery(t, client, "alice")
		require.Equal(t, http.StatusOK, resp.status)
		assert.Equal(t, hosts.Hosts{"h2"}, receiveQueried(t, querier))
	})

	t.Run("principal with no host in query is forbidden", func(t *testing.T) {
		resp := postQuery(t, client, "bob")
		require.Equal(t, http.StatusForbidden, resp.status)
		var problem huma.ErrorModel
		require.NoError(t, json.Unmarshal(resp.body, &problem))
		assert.Equal(t, "no authorized hosts in query", problem.Detail)
		assert.Empty(t, querier.queried)
	})

	t.Run("request without credential is unauthenticated", func(t *testing.T) {
		resp := postQuery(t, client, "")
		require.Equal(t, http.StatusUnauthorized, resp.status)
		assert.Empty(t, querier.queried)
	})
}

// TestServer_WithKeysAndAuthorizer pins that the key check runs before the authorizer: a query
// needs one of the keys as `Authorization: Bearer` and the identity the authorizer reads
func TestServer_WithKeysAndAuthorizer(t *testing.T) {
	querier := &recordingQuerier{queried: make(chan hosts.Hosts, 1)}
	authorizer := headerAuthorizer{scopes: map[string]hosts.Hosts{"alice": {"h2"}}}
	client := startServer(t, querier, server.WithKeys(testKey), server.WithAuthorizer(authorizer))

	body, err := json.Marshal(query.Args{Query: "sip", Ifaces: "eth0", Format: "json", QueryHosts: "h1,h2,h3"})
	require.NoError(t, err)

	tests := []struct {
		name            string
		key             string
		principal       string
		status          int
		wwwAuthenticate string
	}{
		{name: "no key", principal: "alice", status: http.StatusUnauthorized, wwwAuthenticate: api.BearerScheme},
		{name: "wrong key", key: testKey[1:] + "0", principal: "alice", status: http.StatusUnauthorized, wwwAuthenticate: api.BearerScheme},
		{name: "key without principal", key: testKey, status: http.StatusUnauthorized},
		{name: "key with unknown principal", key: testKey, principal: "mallory", status: http.StatusForbidden},
		{name: "key with principal", key: testKey, principal: "alice", status: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, "http://unix"+api.QueryRoute, bytes.NewReader(body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			if tt.key != "" {
				req.Header.Set("Authorization", api.BearerScheme+" "+tt.key)
			}
			if tt.principal != "" {
				req.Header.Set("X-Test-Principal", tt.principal)
			}
			resp, err := client.Do(req)
			require.NoError(t, err)
			_, err = io.Copy(io.Discard, resp.Body)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			require.Equal(t, tt.status, resp.StatusCode)
			assert.Equal(t, tt.wwwAuthenticate, resp.Header.Get("WWW-Authenticate"))
			if tt.status != http.StatusOK {
				assert.Empty(t, querier.queried)
				return
			}
			assert.Equal(t, hosts.Hosts{"h2"}, receiveQueried(t, querier))
		})
	}
}

// TestServer_RejectedRequests_LeaveRateLimitUntouched pins that authorization runs before the
// rate limiter on both query routes: a burst of rejected requests must not consume the shared
// budget, whereas the same number of entitled requests exhausts it
func TestServer_RejectedRequests_LeaveRateLimitUntouched(t *testing.T) {
	const burst = 2

	for _, route := range []string{api.QueryRoute, api.SSEQueryRoute} {
		t.Run(route, func(t *testing.T) {
			querier := &recordingQuerier{queried: make(chan hosts.Hosts, 1)}
			authorizer := headerAuthorizer{scopes: map[string]hosts.Hosts{"alice": {"h1"}}}
			client := startServer(t, querier,
				server.WithAuthorizer(authorizer),
				// the budget never refills during the test, so only the burst is available
				server.WithQueryRateLimit(rate.Every(time.Hour), burst, 0),
			)

			for i := 0; i < burst; i++ {
				resp := postQueryTo(t, client, route, "")
				require.Equal(t, http.StatusUnauthorized, resp.status, "rejected request %d", i)
			}

			for i := 0; i < burst; i++ {
				resp := postQueryTo(t, client, route, "alice")
				require.Equal(t, http.StatusOK, resp.status, "entitled request %d after rejected burst", i)
				assert.Equal(t, hosts.Hosts{"h1"}, receiveQueried(t, querier))
			}

			resp := postQueryTo(t, client, route, "alice")
			require.Equal(t, http.StatusTooManyRequests, resp.status, "burst must be exhausted by entitled requests only")
			assert.Empty(t, querier.queried)
		})
	}
}

// rejectingAuthorizer rejects every request as unauthenticated
type rejectingAuthorizer struct{}

func (rejectingAuthorizer) Authorize(context.Context, authz.Request) (authz.Scope, error) {
	return nil, authz.ErrUnauthenticated
}

// validateGETRoute is the GET validation route with valid query args
const validateGETRoute = api.ValidationRoute + "?query=sip&ifaces=eth0&format=json&query_hosts=h1"

// validArgsBody returns valid distributed query args as a JSON body
func validArgsBody(t *testing.T) []byte {
	t.Helper()
	body, err := json.Marshal(query.Args{Query: "sip", Ifaces: "eth0", Format: "json", QueryHosts: "h1"})
	require.NoError(t, err)
	return body
}

// TestServer_WithAuthorizer_OpenRoutesStayOpen pins that the info routes answer without a
// credential while an authorizer that rejects everything is configured
func TestServer_WithAuthorizer_OpenRoutesStayOpen(t *testing.T) {
	client := startServer(t, &recordingQuerier{queried: make(chan hosts.Hosts, 1)},
		server.WithAuthorizer(rejectingAuthorizer{}),
	)

	validArgs := validArgsBody(t)

	tests := []struct {
		name   string
		method string
		path   string
		body   []byte
		status int
	}{
		{name: "health", method: http.MethodGet, path: api.HealthRoute, status: http.StatusOK},
		{name: "ready", method: http.MethodGet, path: api.ReadyRoute, status: http.StatusOK},
		{name: "info", method: http.MethodGet, path: api.InfoRoute, status: http.StatusOK},
		// control: the query routes are guarded by the same authorizer
		{name: "validate GET is rejected", method: http.MethodGet, path: validateGETRoute, status: http.StatusUnauthorized},
		{name: "validate POST is rejected", method: http.MethodPost, path: api.ValidationRoute, body: validArgs, status: http.StatusUnauthorized},
		{name: "query POST is rejected", method: http.MethodPost, path: api.QueryRoute, body: validArgs, status: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := doRequest(t, client, tt.method, tt.path, tt.body, "")

			assert.Equal(t, tt.status, resp.status)
		})
	}
}

// TestServer_ValidationRoutes_Authorization pins that the authorizer guards both validation
// routes, and that they stay open without an authorizer
func TestServer_ValidationRoutes_Authorization(t *testing.T) {
	headerAuth := server.WithAuthorizer(headerAuthorizer{scopes: map[string]hosts.Hosts{
		"alice": {"h1"},
		"bob":   {"elsewhere"},
	}})

	tests := []struct {
		name      string
		opts      []server.Option
		principal string
		status    int
	}{
		{name: "no credential", opts: []server.Option{headerAuth}, status: http.StatusUnauthorized},
		{name: "invalid credential", opts: []server.Option{server.WithAuthorizer(rejectingAuthorizer{})}, principal: "alice", status: http.StatusUnauthorized},
		{name: "unknown principal", opts: []server.Option{headerAuth}, principal: "mallory", status: http.StatusForbidden},
		{name: "valid credential", opts: []server.Option{headerAuth}, principal: "alice", status: http.StatusNoContent},
		// validation runs no query, so the scope does not narrow it
		{name: "valid credential, no host in scope", opts: []server.Option{headerAuth}, principal: "bob", status: http.StatusNoContent},
		{name: "no authorizer", status: http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			querier := &recordingQuerier{queried: make(chan hosts.Hosts, 1)}
			client := startServer(t, querier, tt.opts...)

			get := doRequest(t, client, http.MethodGet, validateGETRoute, nil, tt.principal)
			post := doRequest(t, client, http.MethodPost, api.ValidationRoute, validArgsBody(t), tt.principal)

			assert.Equal(t, tt.status, get.status, "GET body: %s", get.body)
			assert.Equal(t, tt.status, post.status, "POST body: %s", post.body)
			assert.Empty(t, querier.queried)
		})
	}
}

// TestServer_ValidationRoutes_BypassRateLimit pins that validation neither consumes the query
// budget nor is blocked once it is exhausted
func TestServer_ValidationRoutes_BypassRateLimit(t *testing.T) {
	const burst = 1

	querier := &recordingQuerier{queried: make(chan hosts.Hosts, 1)}
	authorizer := headerAuthorizer{scopes: map[string]hosts.Hosts{"alice": {"h1"}}}
	client := startServer(t, querier,
		server.WithAuthorizer(authorizer),
		// the budget never refills during the test, so only the burst is available
		server.WithQueryRateLimit(rate.Every(time.Hour), burst, 0),
	)

	validate := func(t *testing.T) {
		t.Helper()
		get := doRequest(t, client, http.MethodGet, validateGETRoute, nil, "alice")
		require.Equal(t, http.StatusNoContent, get.status, "GET body: %s", get.body)
		post := doRequest(t, client, http.MethodPost, api.ValidationRoute, validArgsBody(t), "alice")
		require.Equal(t, http.StatusNoContent, post.status, "POST body: %s", post.body)
	}

	for i := 0; i < 2*burst; i++ {
		validate(t)
	}

	for i := 0; i < burst; i++ {
		resp := postQuery(t, client, "alice")
		require.Equal(t, http.StatusOK, resp.status, "query %d after validations", i)
		assert.Equal(t, hosts.Hosts{"h1"}, receiveQueried(t, querier))
	}
	resp := postQuery(t, client, "alice")
	require.Equal(t, http.StatusTooManyRequests, resp.status, "burst must be exhausted by queries only")

	validate(t)
}

func TestServer_WithoutAuthorizer_QueriesRunUnscoped(t *testing.T) {
	querier := &recordingQuerier{queried: make(chan hosts.Hosts, 1)}
	client := startServer(t, querier)

	resp := postQuery(t, client, "")
	require.Equal(t, http.StatusOK, resp.status)
	assert.Equal(t, hosts.Hosts{"h1", "h2", "h3"}, receiveQueried(t, querier))
}

// TestServer_SSERoute_ScopeExcludesEveryHost_QueryErrorForbidden pins that on the streaming
// route a query whose every host ID is outside the scope is answered as an open event stream
// carrying exactly one query-error event with the runner's 403, and that no sensor is contacted
func TestServer_SSERoute_ScopeExcludesEveryHost_QueryErrorForbidden(t *testing.T) {
	querier := &recordingQuerier{queried: make(chan hosts.Hosts, 1)}
	authorizer := headerAuthorizer{scopes: map[string]hosts.Hosts{"bob": {"elsewhere"}}}
	client := startServer(t, querier, server.WithAuthorizer(authorizer))

	resp := postQueryTo(t, client, api.SSEQueryRoute, "bob")

	require.Equal(t, http.StatusOK, resp.status)
	assert.Contains(t, resp.contentType, "text/event-stream")
	events := parseSSE(resp.body)
	require.Len(t, events, 1, "body:\n%s", resp.body)
	require.Equal(t, string(api.StreamEventQueryError), events[0].event)
	var detail query.DetailError
	require.NoError(t, json.Unmarshal([]byte(events[0].data), &detail))
	assert.Equal(t, http.StatusForbidden, detail.Status)
	assert.Equal(t, "no authorized hosts in query", detail.Detail)
	assert.Empty(t, querier.queried)
}

// TestServer_SSERoute_AuthorizerRejection_PlainProblemResponse pins that a rejection by the
// authorizer is answered on the streaming route exactly as on the plain route: a problem
// response with the rejection's status, and no event stream is opened
func TestServer_SSERoute_AuthorizerRejection_PlainProblemResponse(t *testing.T) {
	querier := &recordingQuerier{queried: make(chan hosts.Hosts, 1)}
	authorizer := headerAuthorizer{scopes: map[string]hosts.Hosts{"alice": {"h1"}}}
	client := startServer(t, querier, server.WithAuthorizer(authorizer))

	resp := postQueryTo(t, client, api.SSEQueryRoute, "")

	require.Equal(t, http.StatusUnauthorized, resp.status)
	assert.Contains(t, resp.contentType, "application/problem+json")
	assert.NotContains(t, resp.contentType, "text/event-stream")
	var problem huma.ErrorModel
	require.NoError(t, json.Unmarshal(resp.body, &problem))
	assert.Equal(t, http.StatusUnauthorized, problem.Status)
	assert.Equal(t, api.DetailUnauthenticated, problem.Detail)
	assert.Empty(t, querier.queried)
}

// wideningScope returns a host ID it was not given, which the runner treats as an authorizer
// failure
type wideningScope struct{}

func (wideningScope) Principal() string { return "carol" }

func (wideningScope) Filter(_ context.Context, hostIDs hosts.Hosts) (hosts.Hosts, error) {
	return append(hostIDs, "not-requested"), nil
}

// wideningAuthorizer admits every request with a scope that widens the host list
type wideningAuthorizer struct{}

func (wideningAuthorizer) Authorize(context.Context, authz.Request) (authz.Scope, error) {
	return wideningScope{}, nil
}

// TestServer_SSERoute_RunnerAuthorizationFailure_QueryErrorUnavailable pins that an
// authorization failure raised by the runner after the stream is open is delivered as a
// query-error event carrying the runner's 503, not a hard-coded 500
func TestServer_SSERoute_RunnerAuthorizationFailure_QueryErrorUnavailable(t *testing.T) {
	querier := &recordingQuerier{queried: make(chan hosts.Hosts, 1)}
	client := startServer(t, querier, server.WithAuthorizer(wideningAuthorizer{}))

	resp := postQueryTo(t, client, api.SSEQueryRoute, "carol")

	require.Equal(t, http.StatusOK, resp.status)
	events := parseSSE(resp.body)
	require.Len(t, events, 1, "body:\n%s", resp.body)
	require.Equal(t, string(api.StreamEventQueryError), events[0].event)
	var detail query.DetailError
	require.NoError(t, json.Unmarshal([]byte(events[0].data), &detail))
	assert.Equal(t, http.StatusServiceUnavailable, detail.Status)
	assert.Equal(t, "authorization unavailable", detail.Detail)
	assert.Empty(t, querier.queried)
}
