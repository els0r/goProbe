package api

import (
	"path"
	"path/filepath"
	"strings"
)

const (
	// SchemeHTTP is the URL scheme of plain HTTP API requests and the default of the API clients
	SchemeHTTP = "http"
	// SchemeHTTPS is the URL scheme of API requests over TLS
	SchemeHTTPS = "https"

	unixPrefix   = "unix:"
	schemeSuffix = "://"
	httpPrefix   = SchemeHTTP + schemeSuffix
	httpsPrefix  = SchemeHTTPS + schemeSuffix
)

// ExtractUnixSocket determines whether the provided address contains a unix:
// prefix. If so, it will treat the remainder as the path to the socket
func ExtractUnixSocket(addr string) (socketFile string) {
	if strings.HasPrefix(addr, unixPrefix) {
		socketFile = filepath.Clean(strings.TrimPrefix(addr, unixPrefix))
	}
	return
}

// ExtractSchemeAddr extracts an http:// or https:// prefix from the address and returns
// its scheme (SchemeHTTP or SchemeHTTPS, without the "://") with the trimmed address. If
// no such prefix is found, scheme is empty and the input to the function will be returned
// in address
func ExtractSchemeAddr(addr string) (scheme string, address string) {
	switch {
	case strings.HasPrefix(addr, unixPrefix):
		return "", filepath.Clean(strings.TrimPrefix(addr, unixPrefix))
	case strings.HasPrefix(addr, httpPrefix):
		return SchemeHTTP, path.Clean(strings.TrimPrefix(addr, httpPrefix))
	case strings.HasPrefix(addr, httpsPrefix):
		return SchemeHTTPS, path.Clean(strings.TrimPrefix(addr, httpsPrefix))
	}
	return "", addr
}

// NormalizeScheme returns scheme in lower case and without a trailing "://", so that
// e.g. "HTTPS" and "https://" both yield "https"
func NormalizeScheme(scheme string) string {
	return strings.TrimSuffix(strings.ToLower(scheme), schemeSuffix)
}
