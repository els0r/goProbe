package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testTimeout  = 5 * time.Second
	loopbackAddr = "127.0.0.1:0"
)

// stubRunner answers every query with an empty result
type stubRunner struct{}

func (stubRunner) Run(context.Context, *query.Args) (*results.Result, error) {
	return &results.Result{}, nil
}

// socketAddr returns a unix socket address in a directory of its own. t.TempDir embeds the
// test name, which can exceed the length limit of a socket path
func socketAddr(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "gp")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })
	return "unix:" + filepath.Join(dir, "s.sock")
}

// newListenerServer builds a server with metrics and profiling enabled and the query API
// registered
func newListenerServer(apiAddr, observabilityAddr string) *DefaultServer {
	s := NewDefault("test", apiAddr,
		WithMetrics(true),
		WithProfiling(true),
		WithNoRecursionDetection(),
		WithObservabilityAddr(observabilityAddr),
	)
	api.RegisterQueryAPI(s.API(), "test", stubRunner{}, nil)
	return s
}

// startServer binds the addresses of s the way Serve does, serves them and returns the
// listeners and the channel receiving the result
func startServer(t *testing.T, s *DefaultServer) ([]net.Listener, <-chan error) {
	t.Helper()
	listeners, err := s.listen()
	require.NoError(t, err)
	served := make(chan error, 1)
	go func() { served <- s.serve(listeners) }()
	t.Cleanup(func() { assert.NoError(t, s.Shutdown(context.Background())) })
	return listeners, served
}

// awaitServed returns the result of serving
func awaitServed(t *testing.T, served <-chan error) error {
	t.Helper()
	select {
	case err := <-served:
		return err
	case <-time.After(testTimeout):
		t.Fatal("serving did not return")
		return nil
	}
}

// do sends a request to the listener address and returns the status and body of the response
func do(t *testing.T, addr net.Addr, method, path, body string) (int, string) {
	t.Helper()
	client := &http.Client{
		Timeout: testTimeout,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return net.Dial(addr.Network(), addr.String())
			},
		},
	}
	req, err := http.NewRequest(method, "http://test"+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	require.NoError(t, err)
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return resp.StatusCode, string(b)
}

func requireClosed(t *testing.T, network, addr string) {
	t.Helper()
	conn, err := net.Dial(network, addr)
	if err == nil {
		require.NoError(t, conn.Close())
	}
	require.Error(t, err, "%s still accepts connections", addr)
}

func TestObservabilityHandler(t *testing.T) {
	metricsHandler := promhttp.HandlerFor(prometheus.NewRegistry(), promhttp.HandlerOpts{})

	handlers := []struct {
		name      string
		metrics   http.Handler
		profiling bool
	}{
		{name: "metrics and profiling", metrics: metricsHandler, profiling: true},
		{name: "metrics only", metrics: metricsHandler},
		{name: "profiling only", profiling: true},
		{name: "none"},
	}
	for _, h := range handlers {
		handler := newObservabilityHandler(h.metrics, h.profiling)
		for _, route := range []struct {
			path   string
			served bool
		}{
			{path: "/metrics", served: h.metrics != nil},
			{path: "/debug/pprof/", served: h.profiling},
			{path: "/debug/pprof/cmdline", served: h.profiling},
			{path: "/debug/pprof/symbol", served: h.profiling},
			{path: "/debug/pprof/heap", served: h.profiling},
			{path: "/debug/pprof/unknown"},
			{path: "/"},
			{path: "/metrics/unknown"},
			{path: api.HealthRoute},
		} {
			t.Run(h.name+route.path, func(t *testing.T) {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route.path, nil))

				expected := http.StatusNotFound
				if route.served {
					expected = http.StatusOK
				}
				assert.Equal(t, expected, rec.Code)
			})
		}
	}
}

func TestObservabilityRoutes_OnAPIListener(t *testing.T) {
	tests := []struct {
		name      string
		opts      []Option
		metrics   int
		profiling int
	}{
		{name: "both", opts: []Option{WithMetrics(true), WithProfiling(true)}, metrics: http.StatusOK, profiling: http.StatusOK},
		{name: "metrics only", opts: []Option{WithMetrics(true)}, metrics: http.StatusOK, profiling: http.StatusNotFound},
		{name: "profiling only", opts: []Option{WithProfiling(true)}, metrics: http.StatusNotFound, profiling: http.StatusOK},
		{name: "none", metrics: http.StatusNotFound, profiling: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewDefault("test", loopbackAddr, tt.opts...)
			listeners, _ := startServer(t, s)
			require.Len(t, listeners, 1)

			for path, expected := range map[string]int{
				"/metrics":             tt.metrics,
				"/debug/pprof/":        tt.profiling,
				"/debug/pprof/cmdline": tt.profiling,
				"/debug/pprof/heap":    tt.profiling,
			} {
				status, _ := do(t, listeners[0].Addr(), http.MethodGet, path, "")
				assert.Equal(t, expected, status, path)
			}
		})
	}
}

func TestObservabilityRoutes_OnOwnListener(t *testing.T) {
	for _, tt := range []struct {
		name string
		addr string
	}{
		{name: "host:port", addr: loopbackAddr},
		{name: "unix socket", addr: socketAddr(t)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			listeners, _ := startServer(t, newListenerServer(loopbackAddr, tt.addr))
			require.Len(t, listeners, 2)
			apiAddr, observabilityAddr := listeners[0].Addr(), listeners[1].Addr()

			for _, path := range []string{"/metrics", "/debug/pprof/"} {
				status, _ := do(t, observabilityAddr, http.MethodGet, path, "")
				assert.Equal(t, http.StatusOK, status, "%s on the observability listener", path)
				status, _ = do(t, apiAddr, http.MethodGet, path, "")
				assert.Equal(t, http.StatusNotFound, status, "%s on the API listener", path)
			}
			status, _ := do(t, observabilityAddr, http.MethodGet, api.HealthRoute, "")
			assert.Equal(t, http.StatusNotFound, status)
		})
	}
}

// TestRequestMetrics_OnObservabilityListener pins that the observability listener reports the
// requests the API listener answered and none of its own
func TestRequestMetrics_OnObservabilityListener(t *testing.T) {
	listeners, _ := startServer(t, newListenerServer(loopbackAddr, loopbackAddr))
	require.Len(t, listeners, 2)
	apiAddr, observabilityAddr := listeners[0].Addr(), listeners[1].Addr()

	status, _ := do(t, observabilityAddr, http.MethodGet, "/debug/pprof/", "")
	require.Equal(t, http.StatusOK, status)
	status, body := do(t, apiAddr, http.MethodPost, api.QueryRoute, `{"query":"sip","ifaces":"eth0"}`)
	require.Equal(t, http.StatusOK, status, body)

	status, body = do(t, observabilityAddr, http.MethodGet, "/metrics", "")
	require.Equal(t, http.StatusOK, status)

	var series []string
	for line := range strings.Lines(body) {
		if strings.HasPrefix(line, "test_api_requests_total{") {
			series = append(series, strings.TrimSpace(line))
		}
	}
	require.Len(t, series, 1, "only the query must be counted")
	assert.Contains(t, series[0], `path="`+api.QueryRoute+`"`)
	assert.True(t, strings.HasSuffix(series[0], "} 1"), series[0])
}

func TestServe_ObservabilityListenerOnly(t *testing.T) {
	s := newListenerServer("", loopbackAddr)
	listeners, served := startServer(t, s)
	require.Len(t, listeners, 1)

	for path, expected := range map[string]int{
		"/metrics":      http.StatusOK,
		"/debug/pprof/": http.StatusOK,
		api.HealthRoute: http.StatusNotFound,
		api.QueryRoute:  http.StatusNotFound,
	} {
		status, _ := do(t, listeners[0].Addr(), http.MethodGet, path, "")
		assert.Equal(t, expected, status, path)
	}

	require.NoError(t, s.Shutdown(context.Background()))
	require.ErrorIs(t, awaitServed(t, served), http.ErrServerClosed)
	requireClosed(t, "tcp", listeners[0].Addr().String())
}

func TestServe_AddressInUse(t *testing.T) {
	occupied, err := net.Listen("tcp", loopbackAddr)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, occupied.Close()) })
	free := socketAddr(t)

	for _, tt := range []struct {
		name              string
		apiAddr           string
		observabilityAddr string
	}{
		{name: "API", apiAddr: occupied.Addr().String(), observabilityAddr: free},
		{name: "observability", apiAddr: free, observabilityAddr: occupied.Addr().String()},
		{name: "observability without API", observabilityAddr: occupied.Addr().String()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newListenerServer(tt.apiAddr, tt.observabilityAddr)
			served := make(chan error, 1)
			go func() { served <- s.Serve() }()

			require.ErrorIs(t, awaitServed(t, served), syscall.EADDRINUSE)
			requireClosed(t, "unix", api.ExtractUnixSocket(free))
		})
	}
}

var errAccept = errors.New("accept failed")

// failingListener fails to accept connections
type failingListener struct{ net.Listener }

func (failingListener) Accept() (net.Conn, error) { return nil, errAccept }

func TestServe_ListenerFails(t *testing.T) {
	for i, name := range []string{"API", "observability"} {
		t.Run(name, func(t *testing.T) {
			s := newListenerServer(loopbackAddr, loopbackAddr)
			listeners, err := s.listen()
			require.NoError(t, err)
			require.Len(t, listeners, 2)
			listeners[i] = failingListener{listeners[i]}

			served := make(chan error, 1)
			go func() { served <- s.serve(listeners) }()

			err = awaitServed(t, served)
			require.ErrorIs(t, err, errAccept)
			require.NotErrorIs(t, err, http.ErrServerClosed)
			assert.ErrorContains(t, err, name)
			for _, l := range listeners {
				requireClosed(t, "tcp", l.Addr().String())
			}
		})
	}
}

// TestShutdown pins that Shutdown closes both listeners while a request in progress completes
func TestShutdown(t *testing.T) {
	s := newListenerServer(loopbackAddr, loopbackAddr)
	started, release := make(chan struct{}), make(chan struct{})
	huma.Register(s.API(), huma.Operation{OperationID: "get-slow", Method: http.MethodGet, Path: "/slow"},
		func(context.Context, *struct{}) (*struct{}, error) {
			close(started)
			<-release
			return nil, nil
		})
	listeners, served := startServer(t, s)
	require.Len(t, listeners, 2)

	type response struct {
		status int
		err    error
	}
	responses := make(chan response, 1)
	go func() {
		resp, err := http.Get("http://" + listeners[0].Addr().String() + "/slow")
		if err != nil {
			responses <- response{err: err}
			return
		}
		responses <- response{status: resp.StatusCode, err: resp.Body.Close()}
	}()
	select {
	case <-started:
	case <-time.After(testTimeout):
		t.Fatal("request did not reach the API")
	}

	shutdown := make(chan error, 1)
	go func() { shutdown <- s.Shutdown(context.Background()) }()

	require.ErrorIs(t, awaitServed(t, served), http.ErrServerClosed)
	close(release)
	require.NoError(t, awaitServed(t, shutdown))

	resp := <-responses
	require.NoError(t, resp.err)
	assert.Equal(t, http.StatusNoContent, resp.status)
	for _, l := range listeners {
		requireClosed(t, "tcp", l.Addr().String())
	}
}

func TestShutdown_BeforeServe(t *testing.T) {
	apiAddr, observabilityAddr := socketAddr(t), socketAddr(t)
	s := newListenerServer(apiAddr, observabilityAddr)
	require.NoError(t, s.Shutdown(context.Background()))

	require.ErrorIs(t, s.Serve(), http.ErrServerClosed)
}

func TestWriteOpenAPISpec_WithoutObservabilityRoutes(t *testing.T) {
	onAPI, onOwn := &bytes.Buffer{}, &bytes.Buffer{}
	require.NoError(t, newListenerServer("localhost:8146", "").WriteOpenAPISpec(onAPI))
	require.NoError(t, newListenerServer("localhost:8146", "localhost:6060").WriteOpenAPISpec(onOwn))

	assert.Equal(t, onAPI.String(), onOwn.String())
	assert.NotContains(t, onAPI.String(), "/metrics")
	assert.NotContains(t, onAPI.String(), "/debug/pprof")
}
