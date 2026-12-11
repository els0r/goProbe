package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testKeyA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testKeyB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func TestAPIKeyMiddleware(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(APIKeyMiddleware([]string{testKeyA, testKeyB}, HealthRoute, ReadyRoute))
	for _, path := range []string{HealthRoute, ReadyRoute, InfoRoute, QueryRoute} {
		router.GET(path, func(c *gin.Context) { c.Status(http.StatusOK) })
	}

	tests := []struct {
		name          string
		path          string
		authorization string
		expected      int
	}{
		{name: "no header", path: QueryRoute, expected: http.StatusUnauthorized},
		{name: "empty credential", path: QueryRoute, authorization: "digest ", expected: http.StatusUnauthorized},
		{name: "wrong scheme", path: QueryRoute, authorization: "Bearer " + testKeyA, expected: http.StatusUnauthorized},
		{name: "key without scheme", path: QueryRoute, authorization: testKeyA, expected: http.StatusUnauthorized},
		{name: "wrong key", path: QueryRoute, authorization: "digest " + testKeyA[:63] + "c", expected: http.StatusUnauthorized},
		{name: "key prefix", path: QueryRoute, authorization: "digest " + testKeyA[:32], expected: http.StatusUnauthorized},
		{name: "right key", path: QueryRoute, authorization: "digest " + testKeyA, expected: http.StatusOK},
		{name: "second key", path: QueryRoute, authorization: "digest " + testKeyB, expected: http.StatusOK},
		{name: "scheme is case-insensitive", path: QueryRoute, authorization: "Digest " + testKeyA, expected: http.StatusOK},
		{name: "info needs a key", path: InfoRoute, expected: http.StatusUnauthorized},
		{name: "info with key", path: InfoRoute, authorization: "digest " + testKeyB, expected: http.StatusOK},
		{name: "health is open", path: HealthRoute, expected: http.StatusOK},
		{name: "ready is open", path: ReadyRoute, expected: http.StatusOK},
		{name: "unknown route needs a key", path: "/unknown", expected: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			assert.Equal(t, tt.expected, rec.Code)
			if tt.expected == http.StatusUnauthorized {
				assert.Equal(t, contentTypeHeaderValRFC9457, rec.Header().Get(contentTypeHeaderKey))
				assert.Contains(t, rec.Body.String(), DetailUnauthenticated)
				assert.NotContains(t, rec.Body.String(), testKeyA)
			}
		})
	}
}

func TestCheckAPIKey_NoKeysRejectsEverything(t *testing.T) {
	require.NotEmpty(t, checkAPIKey("digest "+testKeyA, nil))
	require.NotEmpty(t, checkAPIKey("digest ", nil))
}
