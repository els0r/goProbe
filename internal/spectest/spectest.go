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

// ErrorModelRef is the reference to the schema of huma's error responses
const ErrorModelRef = "#/components/schemas/ErrorModel"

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

// AssertNoSecurity asserts that the spec of an API without keys or authorizer declares no
// security: no security scheme, no document-level requirement, no operation with a security
// declaration of its own and no 401 response
func AssertNoSecurity(t testing.TB, oapi *huma.OpenAPI) {
	t.Helper()

	if oapi.Components != nil {
		assert.Empty(t, oapi.Components.SecuritySchemes, "open API declares a security scheme")
	}
	assert.Nil(t, oapi.Security, "open API declares a document-level security requirement")
	for id, op := range Operations(t, oapi) {
		assert.Nil(t, op.Security, "operation %s of an open API declares security", id)
		assert.NotContains(t, op.Responses, "401", "operation %s of an open API lists a 401 response", id)
	}
}

// AssertSecurity asserts that the spec declares the Bearer scheme and requires it at document
// level, that exactly the OpenOperationIDs declare `security: []` and list no 401 response,
// and that every other operation inherits the document's requirement and lists a 401 problem
// response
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
			AssertUnauthorized(t, op)
			continue
		}
		assert.Empty(t, op.Security, "operation %s declares a security requirement of its own", id)
		assert.NotContains(t, op.Responses, "401", "open operation %s lists a 401 response", id)
		open = append(open, id)
	}
	assert.ElementsMatch(t, OpenOperationIDs, open)
}

// AssertUnauthorized asserts that op lists a 401 response whose problem+json content references
// the ErrorModel schema
func AssertUnauthorized(t testing.TB, op *huma.Operation) {
	t.Helper()

	resp, ok := op.Responses["401"]
	require.True(t, ok, "secured operation %s lists no 401 response", op.OperationID)
	require.Contains(t, resp.Content, "application/problem+json", "operation %s", op.OperationID)
	require.NotNil(t, resp.Content["application/problem+json"].Schema, "operation %s", op.OperationID)
	assert.Equal(t, ErrorModelRef, resp.Content["application/problem+json"].Schema.Ref, "operation %s", op.OperationID)
}
