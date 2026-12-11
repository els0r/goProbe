package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateOpenAPISpec(t *testing.T) {
	buf := &bytes.Buffer{}
	s := NewDefault("test", "localhost:8146")

	err := s.WriteOpenAPISpec(buf)
	require.Nil(t, err)
}

func TestNewDefault_Keys(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	tests := []struct {
		name          string
		opts          []Option
		path          string
		authorization string
		expected      int
	}{
		{name: "no keys: info open", path: api.InfoRoute, expected: http.StatusOK},
		{name: "no keys: health open", path: api.HealthRoute, expected: http.StatusOK},
		{name: "keys: info without key", opts: []Option{WithKeys(key)}, path: api.InfoRoute, expected: http.StatusUnauthorized},
		{name: "keys: info with wrong key", opts: []Option{WithKeys(key)}, path: api.InfoRoute, authorization: "digest " + key[1:] + "0", expected: http.StatusUnauthorized},
		{name: "keys: info with key", opts: []Option{WithKeys(key)}, path: api.InfoRoute, authorization: "digest " + key, expected: http.StatusOK},
		{name: "keys: health open", opts: []Option{WithKeys(key)}, path: api.HealthRoute, expected: http.StatusOK},
		{name: "keys: ready open", opts: []Option{WithKeys(key)}, path: api.ReadyRoute, expected: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewDefault("test", "localhost:8146", tt.opts...)

			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			rec := httptest.NewRecorder()
			s.router.ServeHTTP(rec, req)

			assert.Equal(t, tt.expected, rec.Code)
		})
	}
}
