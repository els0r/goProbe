package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/els0r/telemetry/logging"
	"github.com/gin-gonic/gin"
)

// APIKeyScheme is the authorization scheme an API key is presented with:
// `Authorization: digest <key>`
const APIKeyScheme = "digest"

// APIKeyMiddleware answers 401 to every request that does not present one of keys as
// `Authorization: digest <key>`. Requests for one of openPaths pass without a key. Keys are
// compared in constant time and never logged
func APIKeyMiddleware(keys []string, openPaths ...string) gin.HandlerFunc {
	digests := make([][sha256.Size]byte, 0, len(keys))
	for _, key := range keys {
		digests = append(digests, sha256.Sum256([]byte(key)))
	}
	open := make(map[string]struct{}, len(openPaths))
	for _, path := range openPaths {
		open[path] = struct{}{}
	}

	return func(c *gin.Context) {
		if _, isOpen := open[c.Request.URL.Path]; isOpen {
			c.Next()
			return
		}

		reason := checkAPIKey(c.Request.Header.Get("Authorization"), digests)
		if reason == "" {
			c.Next()
			return
		}

		logging.FromContext(c.Request.Context()).Warn("rejected request without valid API key",
			"reason", reason,
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"remote_addr", c.Request.RemoteAddr,
		)
		c.Header(contentTypeHeaderKey, contentTypeHeaderValRFC9457)
		c.AbortWithStatusJSON(http.StatusUnauthorized, &huma.ErrorModel{
			Title:  http.StatusText(http.StatusUnauthorized),
			Status: http.StatusUnauthorized,
			Detail: DetailUnauthenticated,
		})
	}
}

// checkAPIKey returns why the Authorization header value does not carry a valid key, or an
// empty string if it does
func checkAPIKey(header string, digests [][sha256.Size]byte) string {
	if header == "" {
		return "missing authorization header"
	}
	scheme, key, _ := strings.Cut(header, " ")
	if !strings.EqualFold(scheme, APIKeyScheme) {
		return "unsupported authorization scheme"
	}

	// compare against every key so that the time taken does not reveal which one matched
	digest := sha256.Sum256([]byte(strings.TrimSpace(key)))
	match := 0
	for i := range digests {
		match |= subtle.ConstantTimeCompare(digest[:], digests[i][:])
	}
	if match != 1 {
		return "invalid key"
	}
	return ""
}
