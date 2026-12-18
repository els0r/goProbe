package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/els0r/goProbe/v4/internal/spectest"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/distributed/authz"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
	"gopkg.in/yaml.v3"
)

const (
	testKey     = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	securedPath = "/secured"
)

// newTestServer builds a server with metrics and profiling enabled and a secured operation
// registered, as goProbe and global-query register theirs after NewDefault
func newTestServer(t *testing.T, opts ...Option) *DefaultServer {
	t.Helper()
	opts = append([]Option{
		WithMetrics(true),
		WithMetricsRegistry(prometheus.NewRegistry()),
		WithProfiling(true),
		WithNoRecursionDetection(),
	}, opts...)
	s := NewDefault("test", "localhost:8146", opts...)
	huma.Register(s.API(), huma.Operation{OperationID: "get-secured", Method: http.MethodGet, Path: securedPath},
		func(context.Context, *struct{}) (*struct{}, error) { return nil, nil })
	return s
}

// serve sends a GET for path to s, with authorization as the Authorization header if set
func serve(s *DefaultServer, path, authorization string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return rec
}

func TestGenerateOpenAPISpec(t *testing.T) {
	buf := &bytes.Buffer{}
	s := NewDefault("test", "localhost:8146")

	err := s.WriteOpenAPISpec(buf)
	require.Nil(t, err)
}

// stubAuthorizer is an authorizer that rejects every request as unauthenticated
type stubAuthorizer struct{}

func (stubAuthorizer) Authorize(context.Context, authz.Request) (authz.Scope, error) {
	return nil, authz.ErrUnauthenticated
}

func TestNewDefault_DeclaresSecurity(t *testing.T) {
	tests := []struct {
		name    string
		opts    []Option
		secured bool
	}{
		{name: "without keys or authorizer"},
		{name: "with keys", opts: []Option{WithKeys(testKey)}, secured: true},
		{name: "with authorizer", opts: []Option{WithAuthorizer(stubAuthorizer{})}, secured: true},
		{name: "with keys and authorizer", opts: []Option{WithKeys(testKey), WithAuthorizer(stubAuthorizer{})}, secured: true},
		{name: "with a blank key only", opts: []Option{WithKeys("")}, secured: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oapi := newTestServer(t, tt.opts...).API().OpenAPI()

			require.Contains(t, spectest.Operations(t, oapi), "get-secured")
			if !tt.secured {
				spectest.AssertNoSecurity(t, oapi)
				return
			}
			spectest.AssertSecurity(t, oapi)
		})
	}
}

// TestWriteOpenAPISpec_DeclaresSecurity pins the security declaration in the spec as written
// to a file: none without keys, the Bearer requirement with open info operations with keys
func TestWriteOpenAPISpec_DeclaresSecurity(t *testing.T) {
	type spec struct {
		Security   []map[string][]string `yaml:"security"`
		Components struct {
			SecuritySchemes map[string]map[string]string `yaml:"securitySchemes"`
		} `yaml:"components"`
		Paths map[string]map[string]struct {
			Security *[]map[string][]string `yaml:"security"`
		} `yaml:"paths"`
	}
	write := func(t *testing.T, s *DefaultServer) (spec, string) {
		t.Helper()
		buf := &bytes.Buffer{}
		require.NoError(t, s.WriteOpenAPISpec(buf))
		var out spec
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &out))
		return out, buf.String()
	}

	t.Run("without keys", func(t *testing.T) {
		out, raw := write(t, newTestServer(t))

		assert.Nil(t, out.Security)
		assert.Empty(t, out.Components.SecuritySchemes)
		for path, item := range out.Paths {
			assert.Nil(t, item["get"].Security, "%s declares security", path)
		}
		assert.NotContains(t, raw, "security")
	})

	t.Run("with keys", func(t *testing.T) {
		out, raw := write(t, newTestServer(t, WithKeys(testKey)))

		assert.Equal(t, []map[string][]string{{SecuritySchemeBearer: {}}}, out.Security)
		require.Contains(t, out.Components.SecuritySchemes, SecuritySchemeBearer)
		assert.Equal(t, "http", out.Components.SecuritySchemes[SecuritySchemeBearer]["type"])
		assert.Equal(t, "bearer", out.Components.SecuritySchemes[SecuritySchemeBearer]["scheme"])

		for _, path := range []string{api.HealthRoute, api.ReadyRoute, api.InfoRoute} {
			security := out.Paths[path]["get"].Security
			require.NotNil(t, security, "%s declares no security", path)
			assert.Empty(t, *security, "%s must declare security: []", path)
		}
		assert.Nil(t, out.Paths[securedPath]["get"].Security, "%s must inherit the document's security", securedPath)
		assert.Contains(t, raw, "security: []")
	})
}

func TestNewDefault_DeclaresUnauthorized(t *testing.T) {
	noop := func(context.Context, *struct{}) (*struct{}, error) { return nil, nil }

	tests := []struct {
		name                string
		op                  huma.Operation
		expectedDescription string // empty: no 401 response
		expectedDefault     bool   // huma's default error response, declared if op lists no errors
		unsecuredAPI        bool   // the server has no keys and no authorizer
	}{
		{
			name:                "secured",
			op:                  huma.Operation{OperationID: "get-secured"},
			expectedDescription: "Unauthorized",
			expectedDefault:     true,
		},
		{
			name:                "secured with declared errors",
			op:                  huma.Operation{OperationID: "get-secured-errors", Errors: []int{http.StatusUnauthorized, http.StatusForbidden}},
			expectedDescription: "Unauthorized",
		},
		{
			name: "secured with own 401",
			op: huma.Operation{OperationID: "get-secured-own", Responses: map[string]*huma.Response{
				"401": {Description: "own"},
			}},
			expectedDescription: "own",
		},
		{
			name:            "open",
			op:              huma.Operation{OperationID: "get-open", Security: []map[string][]string{}},
			expectedDefault: true,
		},
		{
			name:            "API without keys",
			op:              huma.Operation{OperationID: "get-unsecured"},
			unsecuredAPI:    true,
			expectedDefault: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var opts []Option
			if !tt.unsecuredAPI {
				opts = append(opts, WithKeys(testKey))
			}
			s := NewDefault("test", "localhost:8146", opts...)
			op := tt.op
			op.Method, op.Path = http.MethodGet, "/"+op.OperationID
			huma.Register(s.API(), op, noop)

			registered := spectest.Operations(t, s.API().OpenAPI())[op.OperationID]
			require.NotNil(t, registered)

			if tt.expectedDefault {
				assert.Contains(t, registered.Responses, "default")
			} else {
				assert.NotContains(t, registered.Responses, "default")
			}
			if tt.expectedDescription == "" {
				assert.NotContains(t, registered.Responses, "401")
				return
			}
			require.Contains(t, registered.Responses, "401")
			assert.Equal(t, tt.expectedDescription, registered.Responses["401"].Description)
		})
	}
}

// TestWriteOpenAPISpec_DeclaresUnauthorized pins the 401 response of a secured operation in the
// spec as written to a file by a server with keys, and that it shares the one error schema of
// the spec
func TestWriteOpenAPISpec_DeclaresUnauthorized(t *testing.T) {
	buf := &bytes.Buffer{}
	require.NoError(t, newTestServer(t, WithKeys(testKey)).WriteOpenAPISpec(buf))

	type mediaType struct {
		Schema struct {
			Ref string `yaml:"$ref"`
		} `yaml:"schema"`
	}
	var spec struct {
		Components struct {
			Schemas map[string]any `yaml:"schemas"`
		} `yaml:"components"`
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string               `yaml:"description"`
				Content     map[string]mediaType `yaml:"content"`
			} `yaml:"responses"`
		} `yaml:"paths"`
	}
	require.NoError(t, yaml.Unmarshal(buf.Bytes(), &spec))

	require.Contains(t, spec.Paths[securedPath]["get"].Responses, "401")
	unauthorized := spec.Paths[securedPath]["get"].Responses["401"]
	assert.Equal(t, "Unauthorized", unauthorized.Description)
	require.Contains(t, unauthorized.Content, "application/problem+json")
	assert.Equal(t, spectest.ErrorModelRef, unauthorized.Content["application/problem+json"].Schema.Ref)

	var errorSchemas []string
	for name := range spec.Components.Schemas {
		if strings.HasPrefix(name, "ErrorModel") {
			errorSchemas = append(errorSchemas, name)
		}
	}
	assert.Equal(t, []string{"ErrorModel"}, errorSchemas)
}

func TestNewDefault_Keys(t *testing.T) {
	keyed := newTestServer(t, WithKeys(testKey))
	mixed := newTestServer(t, WithKeys(testKey, "", "   "))
	blank := newTestServer(t, WithKeys(""))
	open := newTestServer(t)

	tests := []struct {
		name          string
		server        *DefaultServer
		path          string
		authorization string
		expected      int
	}{
		{name: "keys: secured without header", server: keyed, path: securedPath, expected: http.StatusUnauthorized},
		{name: "keys: secured with unknown scheme", server: keyed, path: securedPath, authorization: "Basic " + testKey, expected: http.StatusUnauthorized},
		{name: "keys: secured with wrong key", server: keyed, path: securedPath, authorization: "Bearer " + testKey[1:] + "0", expected: http.StatusUnauthorized},
		{name: "keys: secured with bearer key", server: keyed, path: securedPath, authorization: "Bearer " + testKey, expected: http.StatusNoContent},
		{name: "keys: secured with digest key", server: keyed, path: securedPath, authorization: "digest " + testKey, expected: http.StatusNoContent},
		{name: "keys: health open", server: keyed, path: api.HealthRoute, expected: http.StatusOK},
		{name: "keys: ready open", server: keyed, path: api.ReadyRoute, expected: http.StatusOK},
		{name: "keys: info open", server: keyed, path: api.InfoRoute, expected: http.StatusOK},
		{name: "keys: openapi.yaml open", server: keyed, path: "/openapi.yaml", expected: http.StatusOK},
		{name: "keys: openapi.json open", server: keyed, path: "/openapi.json", expected: http.StatusOK},
		{name: "keys: docs open", server: keyed, path: "/docs", expected: http.StatusOK},
		{name: "keys: schemas open", server: keyed, path: "/schemas/ErrorModel.json", expected: http.StatusOK},
		{name: "keys: metrics open", server: keyed, path: "/metrics", expected: http.StatusOK},
		{name: "keys: pprof open", server: keyed, path: "/debug/pprof/", expected: http.StatusOK},
		{name: "mixed blank keys: secured with bare bearer", server: mixed, path: securedPath, authorization: "Bearer", expected: http.StatusUnauthorized},
		{name: "mixed blank keys: secured with bearer and trailing spaces", server: mixed, path: securedPath, authorization: "Bearer   ", expected: http.StatusUnauthorized},
		{name: "mixed blank keys: secured with bare digest", server: mixed, path: securedPath, authorization: "digest", expected: http.StatusUnauthorized},
		{name: "mixed blank keys: secured with bearer key", server: mixed, path: securedPath, authorization: "Bearer " + testKey, expected: http.StatusNoContent},
		{name: "blank key only: secured with bare bearer", server: blank, path: securedPath, authorization: "Bearer", expected: http.StatusUnauthorized},
		{name: "blank key only: secured with bearer key", server: blank, path: securedPath, authorization: "Bearer " + testKey, expected: http.StatusUnauthorized},
		{name: "blank key only: info open", server: blank, path: api.InfoRoute, expected: http.StatusOK},
		{name: "no keys: secured without header", server: open, path: securedPath, expected: http.StatusNoContent},
		{name: "no keys: secured with arbitrary bearer", server: open, path: securedPath, authorization: "Bearer x", expected: http.StatusNoContent},
		{name: "no keys: secured with digest", server: open, path: securedPath, authorization: "digest x", expected: http.StatusNoContent},
		{name: "no keys: info open", server: open, path: api.InfoRoute, expected: http.StatusOK},
		{name: "no keys: health open", server: open, path: api.HealthRoute, expected: http.StatusOK},
		{name: "no keys: openapi.yaml open", server: open, path: "/openapi.yaml", expected: http.StatusOK},
		{name: "no keys: metrics open", server: open, path: "/metrics", expected: http.StatusOK},
		{name: "no keys: pprof open", server: open, path: "/debug/pprof/", expected: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(tt.server, tt.path, tt.authorization)

			assert.Equal(t, tt.expected, rec.Code)
			if tt.expected != http.StatusUnauthorized {
				assert.Empty(t, rec.Header().Get("WWW-Authenticate"))
				return
			}
			assert.Equal(t, api.BearerScheme, rec.Header().Get("WWW-Authenticate"))
			var problem huma.ErrorModel
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &problem))
			assert.Equal(t, api.DetailUnauthenticated, problem.Detail)
		})
	}
}

// TestNewDefault_Keys_RejectedRequestsLeaveRateLimitUntouched pins that the key check runs
// before an operation's own middlewares: a burst of rejected requests must not consume the
// query rate limit, whereas the same number of requests with a key exhausts it
func TestNewDefault_Keys_RejectedRequestsLeaveRateLimitUntouched(t *testing.T) {
	const burst = 2

	// the budget never refills during the test, so only the burst is available
	s := NewDefault("test", "localhost:8146",
		WithKeys(testKey),
		WithQueryRateLimit(rate.Every(time.Hour), burst, 0),
		WithNoRecursionDetection(),
	)
	_, limiter, enabled := s.QueryRateLimiter()
	require.True(t, enabled)
	huma.Register(s.API(), huma.Operation{
		OperationID: "get-limited", Method: http.MethodGet, Path: securedPath,
		Middlewares: huma.Middlewares{api.RateLimitMiddleware(limiter)},
	}, func(context.Context, *struct{}) (*struct{}, error) { return nil, nil })

	for i := 0; i < burst; i++ {
		require.Equal(t, http.StatusUnauthorized, serve(s, securedPath, "").Code, "rejected request %d", i)
	}
	for i := 0; i < burst; i++ {
		require.Equal(t, http.StatusNoContent, serve(s, securedPath, "Bearer "+testKey).Code, "request %d with key after rejected burst", i)
	}
	assert.Equal(t, http.StatusTooManyRequests, serve(s, securedPath, "Bearer "+testKey).Code, "burst must be exhausted by requests with a key only")
}
