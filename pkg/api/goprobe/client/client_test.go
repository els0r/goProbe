package client

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewFromConfig_Authorization(t *testing.T) {
	tests := []struct {
		name     string
		cfg      Config
		expected string
	}{
		{name: "no credential", expected: ""},
		{name: "key", cfg: Config{Key: "legacy"}, expected: "Bearer legacy"},
		{name: "token", cfg: Config{Token: "s3cr3t"}, expected: "Bearer s3cr3t"},
		{name: "token takes precedence over key", cfg: Config{Key: "legacy", Token: "s3cr3t"}, expected: "Bearer s3cr3t"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			received := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				received <- r.Header.Get("Authorization")
			}))
			t.Cleanup(srv.Close)

			tt.cfg.Addr = srv.URL
			c := NewFromConfig(&tt.cfg)
			resp, err := c.Client().Get(c.NewURL("/status"))
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			select {
			case auth := <-received:
				assert.Equal(t, tt.expected, auth)
			default:
				t.Fatal("server received no request")
			}
		})
	}
}

func TestNewFromConfig_Scheme(t *testing.T) {
	tests := []struct {
		name     string
		cfg      Config
		expected string
	}{
		{name: "default", cfg: Config{Addr: "sensor:8145"}, expected: "http://sensor:8145/status"},
		{name: "http", cfg: Config{Addr: "sensor:8145", Scheme: "http"}, expected: "http://sensor:8145/status"},
		{name: "https", cfg: Config{Addr: "sensor:8145", Scheme: "https"}, expected: "https://sensor:8145/status"},
		{name: "https with separator", cfg: Config{Addr: "sensor:8145", Scheme: "https://"}, expected: "https://sensor:8145/status"},
		{name: "scheme in addr", cfg: Config{Addr: "https://sensor:8145", Scheme: "http"}, expected: "https://sensor:8145/status"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, NewFromConfig(&tt.cfg).NewURL("/status"))
		})
	}
}
