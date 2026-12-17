package client

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingServer answers every request with 200 and records its Authorization headers
func recordingServer(t *testing.T) (*httptest.Server, <-chan string) {
	t.Helper()
	received := make(chan string, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Get("Authorization")
	}))
	t.Cleanup(srv.Close)
	return srv, received
}

// redirectingServer redirects every request to target
func redirectingServer(t *testing.T, target string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// headerTransport sets a credential on every request, as a token-forwarding transport would
type headerTransport struct{}

func (headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer forwarded")
	return http.DefaultTransport.RoundTrip(r)
}

func get(t *testing.T, c *DefaultClient) error {
	t.Helper()
	resp, err := c.Client().Get(c.NewURL("/status"))
	if resp != nil {
		require.NoError(t, resp.Body.Close())
	}
	return err
}

func TestDefaultClient_CrossOriginRedirect_SendsNoCredential(t *testing.T) {
	tests := []struct {
		name string
		opt  Option
	}{
		{"bearer token", WithBearerToken("s3cr3t")},
		{"API key", WithAPIKey("legacy")},
		{"custom transport", WithTransport(headerTransport{})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			other, received := recordingServer(t)
			origin := redirectingServer(t, other.URL)

			err := get(t, NewDefault(origin.URL, tt.opt))
			require.ErrorContains(t, err, "different origin")
			select {
			case auth := <-received:
				t.Fatalf("other origin received a request (Authorization: %q)", auth)
			default:
			}
		})
	}
}

func TestDefaultClient_SameOriginRedirect_KeepsCredential(t *testing.T) {
	received := make(chan string, 16)
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/moved", http.StatusFound)
	})
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Get("Authorization")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	require.NoError(t, get(t, NewDefault(srv.URL, WithBearerToken("s3cr3t"))))
	select {
	case auth := <-received:
		assert.Equal(t, "Bearer s3cr3t", auth)
	default:
		t.Fatal("redirect target received no request")
	}
}

// stubTransport answers every request with 200 without dialing and records its Authorization header
type stubTransport struct{ received chan string }

func (s stubTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	s.received <- r.Header.Get("Authorization")
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
}

func TestDefaultClient_Credential_RequiresProtectedConnection(t *testing.T) {
	credentials := []struct {
		name string
		opt  Option
	}{
		{"bearer token", WithBearerToken("s3cr3t")},
		{"API key", WithAPIKey("0123456789abcdef0123456789abcdef")},
	}
	tests := []struct {
		name      string
		addr      string
		expectErr bool
	}{
		{name: "bare host:port defaults to http", addr: "query.example.com:8146", expectErr: true},
		{name: "remote http", addr: "http://query.example.com:8146", expectErr: true},
		{name: "remote http IP", addr: "http://192.0.2.10:8145", expectErr: true},
		{name: "remote https", addr: "https://query.example.com:8146"},
		{name: "unix socket", addr: "unix:/run/global-query.sock"},
		{name: "loopback IPv4", addr: "http://127.0.0.1:8146"},
		{name: "loopback IPv6", addr: "http://[::1]:8146"},
		{name: "localhost", addr: "localhost:8146"},
	}
	for _, cred := range credentials {
		for _, tt := range tests {
			t.Run(cred.name+"/"+tt.name, func(t *testing.T) {
				stub := stubTransport{received: make(chan string, 1)}
				err := get(t, NewDefault(tt.addr, cred.opt, WithTransport(stub)))
				if tt.expectErr {
					require.ErrorIs(t, err, ErrCleartextCredential)
					assert.Empty(t, stub.received, "request was sent")
					return
				}
				require.NoError(t, err)
				require.Len(t, stub.received, 1)
				assert.NotEmpty(t, <-stub.received, "credential was not sent")
			})
		}
	}
}

func TestDefaultClient_NoCredential_AllowsRemoteHTTP(t *testing.T) {
	stub := stubTransport{received: make(chan string, 1)}
	require.NoError(t, get(t, NewDefault("http://query.example.com:8146", WithTransport(stub))))
	require.Len(t, stub.received, 1)
	assert.Empty(t, <-stub.received)
}
