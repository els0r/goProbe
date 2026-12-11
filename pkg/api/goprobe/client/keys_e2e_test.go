package client_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/els0r/goProbe/v4/pkg/api"
	gpclient "github.com/els0r/goProbe/v4/pkg/api/goprobe/client"
	"github.com/els0r/goProbe/v4/pkg/api/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	serverKey   = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	securedPath = "/secured"
)

// startKeyedServer serves an API that requires serverKey for its secured operation on a unix
// socket and returns its address
func startKeyedServer(t *testing.T) string {
	t.Helper()

	// unix socket paths are short-lived and length-limited, so avoid the long t.TempDir()
	dir, err := os.MkdirTemp("", "gpkeys")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s.sock")
	addr := "unix:" + socket

	// client and server share this process and its runtime ID, which the recursion guard rejects
	srv := server.NewDefault("goprobe", addr, server.WithKeys(serverKey), server.WithNoRecursionDetection())
	huma.Register(srv.API(), huma.Operation{OperationID: "get-secured", Method: http.MethodGet, Path: securedPath},
		func(context.Context, *struct{}) (*struct{}, error) { return nil, nil })
	go func() {
		if err := srv.Serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve: %v", err)
		}
	}()
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })

	require.Eventually(t, func() bool {
		conn, err := net.Dial("unix", socket)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	}, 5*time.Second, 10*time.Millisecond)

	return addr
}

func TestKeyFile_EndToEnd(t *testing.T) {
	addr := startKeyedServer(t)

	keyFile := filepath.Join(t.TempDir(), "client.key")
	require.NoError(t, os.WriteFile(keyFile, []byte(serverKey+"\n"), 0o400))
	wrongKeyFile := filepath.Join(t.TempDir(), "wrong.key")
	require.NoError(t, os.WriteFile(wrongKeyFile, []byte(strings.Repeat("f", 64)), 0o400))

	tests := []struct {
		name     string
		cfg      string
		path     string
		expected int
	}{
		{name: "with key_file", cfg: "key_file: " + keyFile, path: securedPath, expected: http.StatusNoContent},
		{name: "without key_file", path: securedPath, expected: http.StatusUnauthorized},
		{name: "with wrong key_file", cfg: "key_file: " + wrongKeyFile, path: securedPath, expected: http.StatusUnauthorized},
		{name: "info without key_file", path: api.InfoRoute, expected: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := gpclient.NewFromReader(strings.NewReader("addr: " + addr + "\n" + tt.cfg + "\n"))
			require.NoError(t, err)

			resp, err := c.Client().Get(c.NewURL(tt.path))
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			assert.Equal(t, tt.expected, resp.StatusCode)
		})
	}
}
