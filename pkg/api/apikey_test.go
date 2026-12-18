package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/els0r/goProbe/v4/internal/logtest"
	"github.com/els0r/telemetry/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testKeyA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testKeyB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	securedPath = "/secured"
	openPath    = "/open"
)

// setupKeyedAPI serves a secured and an open operation behind APIKeyMiddleware
func setupKeyedAPI(t *testing.T, keys ...string) humatest.TestAPI {
	t.Helper()
	_, a := humatest.New(t)
	a.UseMiddleware(APIKeyMiddleware(a, keys))

	handler := func(context.Context, *struct{}) (*struct{}, error) { return nil, nil }
	huma.Register(a, huma.Operation{OperationID: "get-secured", Method: http.MethodGet, Path: securedPath}, handler)
	huma.Register(a, huma.Operation{
		OperationID: "get-open", Method: http.MethodGet, Path: openPath,
		Security: []map[string][]string{},
	}, handler)
	return a
}

func TestAPIKeyMiddleware(t *testing.T) {
	a := setupKeyedAPI(t, testKeyA, testKeyB)

	tests := []struct {
		name          string
		path          string
		authorization string
		expected      int
	}{
		{name: "no header", path: securedPath, expected: http.StatusUnauthorized},
		{name: "empty credential", path: securedPath, authorization: "Bearer ", expected: http.StatusUnauthorized},
		{name: "unknown scheme", path: securedPath, authorization: "Basic " + testKeyA, expected: http.StatusUnauthorized},
		{name: "key without scheme", path: securedPath, authorization: testKeyA, expected: http.StatusUnauthorized},
		{name: "wrong key", path: securedPath, authorization: "Bearer " + testKeyA[:63] + "c", expected: http.StatusUnauthorized},
		{name: "key prefix", path: securedPath, authorization: "Bearer " + testKeyA[:32], expected: http.StatusUnauthorized},
		{name: "bearer key", path: securedPath, authorization: "Bearer " + testKeyA, expected: http.StatusNoContent},
		{name: "second key", path: securedPath, authorization: "Bearer " + testKeyB, expected: http.StatusNoContent},
		{name: "digest key", path: securedPath, authorization: "digest " + testKeyA, expected: http.StatusNoContent},
		{name: "bearer scheme is case-insensitive", path: securedPath, authorization: "bearer " + testKeyA, expected: http.StatusNoContent},
		{name: "digest scheme is case-insensitive", path: securedPath, authorization: "Digest " + testKeyB, expected: http.StatusNoContent},
		{name: "open operation without header", path: openPath, expected: http.StatusNoContent},
		{name: "open operation with wrong key", path: openPath, authorization: "Bearer wrong", expected: http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var headers []any
			if tt.authorization != "" {
				headers = append(headers, "Authorization: "+tt.authorization)
			}
			resp := a.Get(tt.path, headers...)

			assert.Equal(t, tt.expected, resp.Code)
			if tt.expected != http.StatusUnauthorized {
				return
			}
			assert.Equal(t, BearerScheme, resp.Header().Get(wwwAuthenticateHeaderKey))
			assert.Equal(t, contentTypeHeaderValRFC9457, resp.Header().Get(contentTypeHeaderKey))
			assert.Equal(t, DetailUnauthenticated, decodeProblem(t, resp.Body.Bytes()).Detail)
			assert.NotContains(t, resp.Body.String(), testKeyA)
		})
	}
}

// TestAPIKeyMiddleware_RejectedRequest_OneWarningWithoutKey pins the audit line of a rejected
// request: one warning with the reason, never the presented key
func TestAPIKeyMiddleware_RejectedRequest_OneWarningWithoutKey(t *testing.T) {
	records := logtest.Capture[map[string]any](t, logging.LevelInfo)
	a := setupKeyedAPI(t, testKeyA)

	const presented = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	resp := a.Get(securedPath, "Authorization: Bearer "+presented)
	require.Equal(t, http.StatusUnauthorized, resp.Code)

	var warnings []map[string]any
	for _, rec := range records() {
		assert.NotContains(t, fmt.Sprint(rec), presented)
		if rec["level"] == "warn" {
			warnings = append(warnings, rec)
		}
	}
	require.Len(t, warnings, 1)
	assert.Equal(t, "invalid key", warnings[0]["reason"])
}

// TestAPIKeyMiddleware_BlankCredential pins that a request without a credential after the
// scheme is rejected before any key is compared, and that a blank configured key never
// matches: a mix of valid and blank keys accepts the valid key only, blank keys alone accept
// nothing
func TestAPIKeyMiddleware_BlankCredential(t *testing.T) {
	mixed := []string{testKeyA, "", "   "}
	blank := []string{"", "   "}

	tests := []struct {
		name          string
		keys          []string
		authorization string
		expected      int
		reason        string // the reason the rejection is logged with
	}{
		{name: "bare bearer", keys: mixed, authorization: "Bearer", expected: http.StatusUnauthorized, reason: "missing key"},
		{name: "bearer with trailing spaces", keys: mixed, authorization: "Bearer   ", expected: http.StatusUnauthorized, reason: "missing key"},
		{name: "bare digest", keys: mixed, authorization: "digest", expected: http.StatusUnauthorized, reason: "missing key"},
		{name: "digest with trailing spaces", keys: mixed, authorization: "digest   ", expected: http.StatusUnauthorized, reason: "missing key"},
		{name: "valid key", keys: mixed, authorization: "Bearer " + testKeyA, expected: http.StatusNoContent},
		{name: "blank keys only: bare bearer", keys: blank, authorization: "Bearer", expected: http.StatusUnauthorized, reason: "missing key"},
		{name: "blank keys only: key", keys: blank, authorization: "Bearer " + testKeyA, expected: http.StatusUnauthorized, reason: "invalid key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			records := logtest.Capture[map[string]any](t, logging.LevelInfo)
			a := setupKeyedAPI(t, tt.keys...)

			// humatest trims header values, so the request is built here to keep trailing spaces
			req := httptest.NewRequest(http.MethodGet, securedPath, nil)
			req.Header.Set("Authorization", tt.authorization)
			resp := httptest.NewRecorder()
			a.Adapter().ServeHTTP(resp, req)

			assert.Equal(t, tt.expected, resp.Code)
			var reasons []any
			for _, rec := range records() {
				assert.NotContains(t, fmt.Sprint(rec), testKeyA)
				if rec["level"] == "warn" {
					reasons = append(reasons, rec["reason"])
				}
			}
			if tt.expected != http.StatusUnauthorized {
				assert.Empty(t, reasons)
				return
			}
			assert.Equal(t, BearerScheme, resp.Header().Get(wwwAuthenticateHeaderKey))
			assert.Equal(t, DetailUnauthenticated, decodeProblem(t, resp.Body.Bytes()).Detail)
			assert.Equal(t, []any{tt.reason}, reasons)
		})
	}
}

func TestCheckAPIKey_NoKeysRejectsEverything(t *testing.T) {
	require.NotEmpty(t, checkAPIKey("Bearer "+testKeyA, nil))
	require.NotEmpty(t, checkAPIKey("digest "+testKeyA, nil))
	require.NotEmpty(t, checkAPIKey("Bearer ", nil))
}
