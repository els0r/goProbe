package api_test

import (
	"context"
	"testing"

	"github.com/danielgtaylor/huma/v2/sse"
	"github.com/els0r/goProbe/v4/internal/spectest"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/api/server"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// streamingRunner implements api.SSEQueryRunner, as goProbe's runner does
type streamingRunner struct{ plainRunner }

func (streamingRunner) RunStreaming(context.Context, *query.Args, sse.Sender) (*results.Result, error) {
	return results.New(), nil
}

// plainRunner implements query.Runner only
type plainRunner struct{}

func (plainRunner) Run(context.Context, *query.Args) (*results.Result, error) {
	return results.New(), nil
}

// TestRegisterQueryAPI_SensorSpec pins the query operations of a sensor: the streaming route
// exists if the runner streams, no operation declares the statuses of global-query's
// authorizer or describes it, and each declares the 401 of the server's key check if the
// server has keys
func TestRegisterQueryAPI_SensorSpec(t *testing.T) {
	const (
		authorizerSentence = "authorizer"
		testKey            = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)

	tests := []struct {
		name   string
		runner query.Runner
		keys   []string
		want   []string
		absent []string
	}{
		{
			name:   "streaming runner",
			runner: streamingRunner{},
			want:   []string{"query-post-run", "query-post-run-sse", "query-post-validate", "query-get-validate"},
		},
		{
			name:   "streaming runner with keys",
			runner: streamingRunner{},
			keys:   []string{testKey},
			want:   []string{"query-post-run", "query-post-run-sse", "query-post-validate", "query-get-validate"},
		},
		{
			name:   "plain runner",
			runner: plainRunner{},
			want:   []string{"query-post-run", "query-post-validate", "query-get-validate"},
			absent: []string{"query-post-run-sse"},
		},
		{
			name:   "plain runner with keys",
			runner: plainRunner{},
			keys:   []string{testKey},
			want:   []string{"query-post-run", "query-post-validate", "query-get-validate"},
			absent: []string{"query-post-run-sse"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := server.NewDefault("test", "localhost:8146", server.WithKeys(tt.keys...))
			api.RegisterQueryAPI(s.API(), "test", tt.runner, nil)

			ops := spectest.Operations(t, s.API().OpenAPI())
			for _, id := range tt.absent {
				assert.NotContains(t, ops, id)
			}
			for _, id := range tt.want {
				op := ops[id]
				require.NotNil(t, op, "operation %s is not registered", id)
				assert.NotContains(t, op.Responses, "403", id)
				assert.NotContains(t, op.Responses, "503", id)
				assert.NotContains(t, op.Description, authorizerSentence, id)
				if id == "query-post-run" || id == "query-post-run-sse" {
					assert.Contains(t, op.Responses, "422", id)
					assert.Contains(t, op.Responses, "500", id)
				}
				if len(tt.keys) == 0 {
					assert.NotContains(t, op.Responses, "401", id)
					continue
				}
				spectest.AssertUnauthorized(t, op)
			}
		})
	}
}
