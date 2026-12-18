package server

import (
	"context"
	"testing"

	"github.com/els0r/goProbe/v4/internal/spectest"
	"github.com/els0r/goProbe/v4/pkg/api/server"
	"github.com/els0r/goProbe/v4/pkg/distributed/authz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rejectingAuthorizer is an authorizer stub; the sensor server must refuse it before use
type rejectingAuthorizer struct{}

func (rejectingAuthorizer) Authorize(context.Context, authz.Request) (authz.Scope, error) {
	return nil, authz.ErrForbidden
}

func TestNew_RejectsAuthorizer(t *testing.T) {
	require.PanicsWithError(t, errAuthorizerUnsupported.Error(), func() {
		New("127.0.0.1:8145", t.TempDir(), nil, nil, server.WithAuthorizer(rejectingAuthorizer{}))
	})
}

func TestNew_WithoutAuthorizer(t *testing.T) {
	require.NotPanics(t, func() {
		New("127.0.0.1:8145", t.TempDir(), nil, nil)
	})
}

// TestGenerateOpenAPISpec_DeclaresSecurity pins that the spec declares no security without
// keys. With keys, the query, status and config operations inherit the document's Bearer
// requirement and only the info operations are declared open
func TestGenerateOpenAPISpec_DeclaresSecurity(t *testing.T) {
	const testKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	tests := []struct {
		name string
		opts []server.Option
	}{
		{name: "without keys"},
		{name: "with keys", opts: []server.Option{server.WithKeys(testKey)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oapi := New("127.0.0.1:8145", t.TempDir(), nil, nil, tt.opts...).API().OpenAPI()

			if len(tt.opts) == 0 {
				spectest.AssertNoSecurity(t, oapi)
			} else {
				spectest.AssertSecurity(t, oapi)
			}
			ops := spectest.Operations(t, oapi)
			for _, id := range []string{
				"query-post-run", "query-post-run-sse", "query-post-validate", "query-get-validate",
				getStatusSingle, getStatusMultiple,
				getConfigSingle, getConfigMultiple, updateConfigOpName, reloadConfigOpName,
			} {
				assert.Contains(t, ops, id)
			}
		})
	}
}

// TestGenerateOpenAPISpec_QueryRoutesDeclareNoAuthorizationStatuses pins that the sensor's
// query operations declare none of the statuses of global-query's authorizer
func TestGenerateOpenAPISpec_QueryRoutesDeclareNoAuthorizationStatuses(t *testing.T) {
	ops := spectest.Operations(t, New("127.0.0.1:8145", t.TempDir(), nil, nil).API().OpenAPI())

	for _, id := range []string{"query-post-run", "query-post-run-sse", "query-post-validate", "query-get-validate"} {
		t.Run(id, func(t *testing.T) {
			require.Contains(t, ops, id)
			assert.NotContains(t, ops[id].Responses, "403")
			assert.NotContains(t, ops[id].Responses, "503")
		})
	}
}
