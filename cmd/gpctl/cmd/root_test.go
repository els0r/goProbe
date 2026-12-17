package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/els0r/goProbe/v4/cmd/gpctl/pkg/conf"
	apiclient "github.com/els0r/goProbe/v4/pkg/api/client"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestVerifyArgs(t *testing.T) {
	tests := []struct {
		name      string
		addr      string
		expectErr error
		errText   string
	}{
		{name: "unix socket", addr: "unix:/var/run/goprobe"},
		{name: "host:port", addr: "localhost:8145"},
		{name: "IPv6 host:port", addr: "[::1]:8145"},
		{name: "http", addr: "http://192.0.2.10:8145"},
		{name: "https", addr: "https://sensor.example.com:8145"},
		{name: "empty", addr: "", errText: "empty"},
		{name: "unsupported scheme", addr: "ftp://sensor.example.com:8145", expectErr: errUnsupportedScheme},
		{name: "missing port", addr: "sensor.example.com", errText: "missing port"},
		{name: "https missing port", addr: "https://sensor.example.com", errText: "missing port"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			viper.Set(conf.GoProbeServerAddr, tt.addr)

			err := verifyArgs(&cobra.Command{Use: "status"}, nil)
			switch {
			case tt.expectErr != nil:
				require.ErrorIs(t, err, tt.expectErr)
			case tt.errText != "":
				require.ErrorContains(t, err, tt.errText)
			default:
				require.NoError(t, err)
			}
		})
	}
}

// recordingServer answers every request with 200 and records its Authorization header
func recordingServer(t *testing.T, newServer func(http.Handler) *httptest.Server) (*httptest.Server, <-chan string) {
	t.Helper()
	received := make(chan string, 1)
	srv := newServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		received <- r.Header.Get("Authorization")
	}))
	t.Cleanup(srv.Close)
	return srv, received
}

func TestNewClient_KeyFile(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "client.key")
	require.NoError(t, os.WriteFile(keyFile, []byte(testKey+"\n"), 0o400))

	tests := []struct {
		name      string
		newServer func(http.Handler) *httptest.Server
	}{
		{name: "loopback http", newServer: httptest.NewServer},
		{name: "https", newServer: httptest.NewTLSServer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, received := recordingServer(t, tt.newServer)
			// the client dials through http.DefaultTransport; trust the test server's certificate
			defaultTransport := http.DefaultTransport
			http.DefaultTransport = srv.Client().Transport
			t.Cleanup(func() { http.DefaultTransport = defaultTransport })

			viper.Reset()
			viper.Set(conf.GoProbeServerAddr, srv.URL)
			viper.Set(conf.GoProbeServerKeyFile, keyFile)
			require.NoError(t, verifyArgs(&cobra.Command{Use: "status"}, nil))

			c, err := newClient()
			require.NoError(t, err)
			resp, err := c.Client().Get(c.NewURL("/status"))
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			select {
			case auth := <-received:
				assert.Equal(t, "Bearer "+testKey, auth)
			default:
				t.Fatal("server received no request")
			}
		})
	}
}

func TestNewClient_KeyFile_RefusesRemoteHTTP(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "client.key")
	require.NoError(t, os.WriteFile(keyFile, []byte(testKey+"\n"), 0o400))

	viper.Reset()
	viper.Set(conf.GoProbeServerAddr, "http://192.0.2.10:8145")
	viper.Set(conf.GoProbeServerKeyFile, keyFile)

	c, err := newClient()
	require.NoError(t, err)
	_, err = c.Client().Get(c.NewURL("/status"))
	require.ErrorIs(t, err, apiclient.ErrCleartextCredential)
}

func TestNewClient_MissingKeyFile(t *testing.T) {
	viper.Reset()
	viper.Set(conf.GoProbeServerAddr, "localhost:8145")
	viper.Set(conf.GoProbeServerKeyFile, filepath.Join(t.TempDir(), "missing"))

	_, err := newClient()
	require.ErrorIs(t, err, os.ErrNotExist)
}
