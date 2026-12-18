package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/els0r/goProbe/v4/cmd/global-query/pkg/conf"
	"github.com/els0r/goProbe/v4/internal/logtest"
	"github.com/els0r/goProbe/v4/internal/spectest"
	"github.com/els0r/goProbe/v4/pkg/api"
	gqserver "github.com/els0r/goProbe/v4/pkg/api/globalquery/server"
	"github.com/els0r/goProbe/v4/pkg/distributed"
	"github.com/els0r/goProbe/v4/pkg/distributed/authz"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/els0r/goProbe/v4/plugins"
	"github.com/els0r/goProbe/v4/plugins/resolver/stringresolver"
	"github.com/els0r/telemetry/logging"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testQuerierType    = "test-recording"
	testAuthorizerType = "test-header-scope"
	testPrincipalHdr   = "X-Test-Principal"
)

// recordingQuerier records the host IDs it is asked to query and answers nothing
type recordingQuerier struct{ queried chan hosts.Hosts }

func (q *recordingQuerier) Query(_ context.Context, queryHosts hosts.Hosts, _ *query.Args) (<-chan *results.Result, <-chan struct{}) {
	q.queried <- queryHosts
	rc := make(chan *results.Result)
	close(rc)
	kc := make(chan struct{})
	close(kc)
	return rc, kc
}

// testScope keeps the single host ID h2 for its principal
type testScope struct{ principal string }

func (s testScope) Principal() string { return s.principal }

func (s testScope) Filter(_ context.Context, hostIDs hosts.Hosts) (out hosts.Hosts, err error) {
	for _, id := range hostIDs {
		if id == "h2" {
			out = append(out, id)
		}
	}
	return out, nil
}

// testAuthorizer scopes the principal named in a request header to h2
type testAuthorizer struct{}

func (testAuthorizer) Authorize(_ context.Context, req authz.Request) (authz.Scope, error) {
	principal := req.Header(testPrincipalHdr)
	if principal == "" {
		return nil, authz.ErrUnauthenticated
	}
	return testScope{principal: principal}, nil
}

// testQuerier is the querier the test plugin hands out, so tests can observe what was queried
var testQuerier = &recordingQuerier{queried: make(chan hosts.Hosts, 1)}

// the test plugins register exactly like in-tree or contrib plugins do: from init()
func init() {
	plugins.RegisterQuerier(testQuerierType, func(_ context.Context, _ string) (distributed.Querier, error) {
		return testQuerier, nil
	})
	plugins.RegisterAuthorizer(testAuthorizerType, func(_ context.Context, _ string) (authz.Authorizer, error) {
		return testAuthorizer{}, nil
	})
}

// configureServer sets the viper keys a server start reads, selecting the test querier and
// the given authorizer type
func configureServer(t *testing.T, authorizerType string) {
	t.Helper()
	viper.Reset()
	viper.Set("hosts.resolvers", []map[string]string{})
	viper.Set(conf.HostsResolverType, stringresolver.Type)
	viper.Set(conf.QuerierType, testQuerierType)
	viper.Set(conf.APIAuthzType, authorizerType)
}

// startConfiguredServer builds the server from the viper config the way the server command
// does, serves it on a unix socket and returns a client for it
func startConfiguredServer(t *testing.T) *http.Client {
	t.Helper()

	// a short directory: t.TempDir embeds the test name, which exceeds the unix socket path limit
	dir, err := os.MkdirTemp("", "gq")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s.sock")

	srv, err := newAPIServer(context.Background(), "unix:"+socket)
	require.NoError(t, err)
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

	return &http.Client{Transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return net.Dial("unix", socket)
		},
	}}
}

// doQuery posts a query for h1,h2,h3 as the given principal (none if empty). It drains and
// closes the response body before returning, so the server can shut down without stalling
func doQuery(t *testing.T, client *http.Client, principal string) (status int, body []byte) {
	t.Helper()
	header := http.Header{}
	if principal != "" {
		header.Set(testPrincipalHdr, principal)
	}
	return doQueryWithHeader(t, client, header)
}

// doQueryWithHeader posts a query for h1,h2,h3 carrying every value of header. It drains and
// closes the response body before returning, so the server can shut down without stalling
func doQueryWithHeader(t *testing.T, client *http.Client, header http.Header) (status int, body []byte) {
	t.Helper()
	args, err := json.Marshal(query.Args{Query: "sip", Ifaces: "eth0", Format: "json", QueryHosts: "h1,h2,h3"})
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, "http://unix"+api.QueryRoute, bytes.NewReader(args))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	for name, values := range header {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	body, err = io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return resp.StatusCode, body
}

func receiveQueried(t *testing.T) hosts.Hosts {
	t.Helper()
	select {
	case queried := <-testQuerier.queried:
		return queried
	case <-time.After(5 * time.Second):
		t.Fatal("querier was not called")
		return nil
	}
}

// logRecord is the structured view of one captured log line
type logRecord struct {
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

// countUnscopedWarnings counts the warning records announcing unscoped operation
func countUnscopedWarnings(records []logRecord) (n int) {
	for _, rec := range records {
		if rec.Level == "warn" && rec.Msg == msgUnscopedQueries {
			n++
		}
	}
	return n
}

func TestServerCommand_AuthFlags(t *testing.T) {
	viper.Reset()
	cmd, err := serverCommand()
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		key  string
		def  string
	}{
		{name: "authn keys flag", key: conf.APIAuthnKeys, def: "[]"},
		{name: "authn keys file flag", key: conf.APIAuthnKeysFile, def: ""},
		{name: "authz type flag", key: conf.APIAuthzType, def: conf.DefaultAPIAuthzType},
		{name: "authz config flag", key: conf.APIAuthzConfig, def: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flag := cmd.PersistentFlags().Lookup(tc.key)
			require.NotNil(t, flag, "flag --%s", tc.key)
			assert.Equal(t, tc.def, flag.DefValue)
		})
	}
}

func TestCheckKeysFlagWithProfiling(t *testing.T) {
	keysFile := writeKeysFile(t, testKeyA+"\n")

	tests := []struct {
		name      string
		args      []string
		env       map[string]string
		expectErr error
	}{
		{name: "keys flag with profiling", args: []string{"--api.authn.keys=" + testKeyA, "--profiling.enabled"}, expectErr: errKeysFlagWithProfiling},
		{name: "keys flag without profiling", args: []string{"--api.authn.keys=" + testKeyA}},
		{name: "keys file flag with profiling", args: []string{"--api.authn.keys_file=" + keysFile, "--profiling.enabled"}},
		{name: "keys from env with profiling", args: []string{"--profiling.enabled"}, env: map[string]string{envAPIAuthnKeys: testKeyA}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "__"))
			viper.AutomaticEnv()
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			cmd, err := serverCommand()
			require.NoError(t, err)
			require.NoError(t, cmd.ParseFlags(tt.args))

			err = checkKeysFlagWithProfiling(cmd)
			if tt.expectErr != nil {
				require.ErrorIs(t, err, tt.expectErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestAuthOptions_DeclaresSecurity pins that the configured keys and authorizer decide the
// security the spec declares, as written with --openapi.spec-outfile
func TestAuthOptions_DeclaresSecurity(t *testing.T) {
	tests := []struct {
		name       string
		keys       []string
		authorizer string
		secured    bool
	}{
		{name: "without keys or authorizer"},
		{name: "with keys", keys: []string{testKeyA}, secured: true},
		{name: "with authorizer", authorizer: testAuthorizerType, secured: true},
		{name: "with keys and authorizer", keys: []string{testKeyA}, authorizer: testAuthorizerType, secured: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configureServer(t, tt.authorizer)
			viper.Set(conf.APIAuthnKeys, tt.keys)

			opts, err := authOptions(context.Background())
			require.NoError(t, err)
			oapi := gqserver.New("127.0.0.1:8146", nil, nil, opts...).API().OpenAPI()

			if tt.secured {
				spectest.AssertSecurity(t, oapi)
				return
			}
			spectest.AssertNoSecurity(t, oapi)
		})
	}
}

func TestServer_ConfiguredKeys_OverHTTP(t *testing.T) {
	configureServer(t, "")
	viper.Set(conf.APIAuthnKeys, []string{testKeyA})
	client := startConfiguredServer(t)

	t.Run("query without key is unauthenticated", func(t *testing.T) {
		status, body := doQueryWithHeader(t, client, http.Header{})
		require.Equal(t, http.StatusUnauthorized, status, "body: %s", body)
		assert.Empty(t, testQuerier.queried)
	})

	t.Run("query with key runs", func(t *testing.T) {
		status, body := doQueryWithHeader(t, client, http.Header{"Authorization": {api.BearerScheme + " " + testKeyA}})
		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.Equal(t, hosts.Hosts{"h1", "h2", "h3"}, receiveQueried(t))
	})
}

func TestServer_NoAuthorizer_WarnsOnceAtStartup(t *testing.T) {
	t.Run("empty type warns once that queries run unscoped", func(t *testing.T) {
		configureServer(t, "")
		records := logtest.Capture[logRecord](t, logging.LevelDebug)

		_, err := newAPIServer(context.Background(), "localhost:0")
		require.NoError(t, err)

		assert.Equal(t, 1, countUnscopedWarnings(records()), "records: %+v", records())
	})

	t.Run("configured authorizer does not warn", func(t *testing.T) {
		configureServer(t, testAuthorizerType)
		records := logtest.Capture[logRecord](t, logging.LevelDebug)

		_, err := newAPIServer(context.Background(), "localhost:0")
		require.NoError(t, err)

		assert.Equal(t, 0, countUnscopedWarnings(records()), "records: %+v", records())
	})
}

func TestServer_ConfiguredAuthorizer_ScopesQueriesOverHTTP(t *testing.T) {
	configureServer(t, testAuthorizerType)
	client := startConfiguredServer(t)

	t.Run("scoped principal reaches only hosts in scope", func(t *testing.T) {
		status, _ := doQuery(t, client, "alice")
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, hosts.Hosts{"h2"}, receiveQueried(t))
	})

	t.Run("request without credential is unauthenticated", func(t *testing.T) {
		status, body := doQuery(t, client, "")
		require.Equal(t, http.StatusUnauthorized, status, "body: %s", body)
		assert.Empty(t, testQuerier.queried)
	})
}

// The in-tree header authorizer is selected by its type name only, never imported here: the
// test proves that the in-tree authorizer list wires it in and that the repetition check
// holds against the real web framework
const (
	headerAuthorizerType = "header"
	scopeHdr             = "X-GoProbe-Allowed-Hosts"
)

func TestServer_HeaderAuthorizer_OverHTTP(t *testing.T) {
	require.Contains(t, plugins.GetAvailableAuthorizerPlugins(), headerAuthorizerType)

	cfgPath := filepath.Join(t.TempDir(), "header.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("trusted: true\n"), 0o600))

	configureServer(t, headerAuthorizerType)
	viper.Set(conf.APIAuthzConfig, cfgPath)
	client := startConfiguredServer(t)

	t.Run("scope header sent once narrows the query", func(t *testing.T) {
		status, body := doQueryWithHeader(t, client, http.Header{scopeHdr: {"h2"}})
		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.Equal(t, hosts.Hosts{"h2"}, receiveQueried(t))
	})

	t.Run("scope header sent twice is forbidden", func(t *testing.T) {
		status, body := doQueryWithHeader(t, client, http.Header{scopeHdr: {"h2", "h1,h2,h3"}})
		require.Equal(t, http.StatusForbidden, status, "body: %s", body)
		assert.Empty(t, testQuerier.queried)
	})

	t.Run("scope header missing is forbidden", func(t *testing.T) {
		status, body := doQueryWithHeader(t, client, http.Header{})
		require.Equal(t, http.StatusForbidden, status, "body: %s", body)
		assert.Empty(t, testQuerier.queried)
	})
}

func TestServer_HeaderAuthorizer_RefusesToStartUntrusted(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "header.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("trusted: false\n"), 0o600))

	configureServer(t, headerAuthorizerType)
	viper.Set(conf.APIAuthzConfig, cfgPath)

	_, err := newAPIServer(context.Background(), "localhost:0")
	require.ErrorContains(t, err, "trusted: true")
}
