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
