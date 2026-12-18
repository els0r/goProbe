package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/els0r/telemetry/logging"
)

const (
	// BearerScheme is the authorization scheme an API key is presented with:
	// `Authorization: Bearer <key>`
	BearerScheme = "Bearer"

	// legacyKeyScheme is the authorization scheme released global-query builds present an API
	// key with: `Authorization: digest <key>`. It is accepted, but not declared in the spec
	legacyKeyScheme = "digest"

	wwwAuthenticateHeaderKey = "WWW-Authenticate"
)

// APIKeyMiddleware answers 401 to every request for a secured operation that does not present
// one of keys as `Authorization: Bearer <key>` or `Authorization: digest <key>`. An operation is
// secured unless it declares an empty security requirement (`security: []`). Keys are compared
// in constant time and never logged. A blank key never matches: with blank keys only, every
// request for a secured operation is rejected.
//
// huma attaches the API middlewares to an operation when it is registered, so the middleware
// must be installed with UseMiddleware before the first operation is registered
func APIKeyMiddleware(a huma.API, keys []string) func(huma.Context, func(huma.Context)) {
	digests := make([][sha256.Size]byte, 0, len(keys))
	for _, key := range keys {
		if strings.TrimSpace(key) == "" {
			continue
		}
		digests = append(digests, sha256.Sum256([]byte(key)))
	}

	return func(ctx huma.Context, next func(huma.Context)) {
		if isOpenOperation(ctx.Operation()) {
			next(ctx)
			return
		}

		reason := checkAPIKey(ctx.Header("Authorization"), digests)
		if reason == "" {
			next(ctx)
			return
		}

		logger := logging.FromContext(ctx.Context())
		logger.Warn("rejected request without valid API key",
			"reason", reason,
			"method", ctx.Method(),
			"path", ctx.URL().Path,
			"remote_addr", ctx.RemoteAddr(),
		)
		ctx.SetHeader(wwwAuthenticateHeaderKey, BearerScheme)
		if err := huma.WriteErr(a, ctx, http.StatusUnauthorized, DetailUnauthenticated); err != nil {
			logger.Error("failed to write authentication response", "error", err)
		}
	}
}

// isOpenOperation reports whether op declares that it needs no credential (`security: []`).
// An operation without a security declaration inherits the document's requirement
func isOpenOperation(op *huma.Operation) bool {
	return op != nil && op.Security != nil && len(op.Security) == 0
}

// checkAPIKey returns why the Authorization header value does not carry a valid key, or an
// empty string if it does
func checkAPIKey(header string, digests [][sha256.Size]byte) string {
	if header == "" {
		return "missing authorization header"
	}
	scheme, key, _ := strings.Cut(header, " ")
	if !strings.EqualFold(scheme, BearerScheme) && !strings.EqualFold(scheme, legacyKeyScheme) {
		return "unsupported authorization scheme"
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "missing key"
	}

	// compare against every key so that the time taken does not reveal which one matched
	digest := sha256.Sum256([]byte(key))
	match := 0
	for i := range digests {
		match |= subtle.ConstantTimeCompare(digest[:], digests[i][:])
	}
	if match != 1 {
		return "invalid key"
	}
	return ""
}
