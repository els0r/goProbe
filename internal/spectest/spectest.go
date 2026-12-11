// Package spectest is test support for asserting on the security declared in the OpenAPI
// spec of an API server. It is not meant for production code
package spectest

import (
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// OpenOperationIDs are the operations that declare `security: []` and need no credential
var OpenOperationIDs = []string{"get-health", "get-info", "get-ready"}

// Operations returns every operation of the spec by its operation ID
func Operations(t testing.TB, oapi *huma.OpenAPI) map[string]*huma.Operation {
	t.Helper()
	ops := make(map[string]*huma.Operation)
	for _, item := range oapi.Paths {
		for _, op := range []*huma.Operation{
			item.Get, item.Put, item.Post, item.Delete, item.Options, item.Head, item.Patch, item.Trace,
		} {
			if op == nil {
				continue
			}
			require.NotContains(t, ops, op.OperationID, "duplicate operation ID")
			ops[op.OperationID] = op
		}
	}
	return ops
}

// AssertSecurity asserts that the spec declares the Bearer scheme and requires it at document
// level, that exactly the OpenOperationIDs declare `security: []`, and that every other
// operation inherits the document's requirement
func AssertSecurity(t testing.TB, oapi *huma.OpenAPI) {
	t.Helper()

	require.NotNil(t, oapi.Components)
	scheme, ok := oapi.Components.SecuritySchemes["bearer"]
	require.True(t, ok, "security scheme bearer is not declared")
	assert.Equal(t, "http", scheme.Type)
	assert.Equal(t, "bearer", scheme.Scheme)
	assert.Equal(t, []map[string][]string{{"bearer": {}}}, oapi.Security)

	var open []string
	for id, op := range Operations(t, oapi) {
		if op.Security == nil {
			continue
		}
		assert.Empty(t, op.Security, "operation %s declares a security requirement of its own", id)
		open = append(open, id)
	}
	assert.ElementsMatch(t, OpenOperationIDs, open)
}
