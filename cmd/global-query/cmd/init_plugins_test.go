package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/els0r/goProbe/v4/cmd/global-query/pkg/conf"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/plugins/querier/apiclient"
	"github.com/els0r/goProbe/v4/plugins/resolver/stringresolver"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testKeyA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testKeyB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// writeKeysFile writes content to a keys file and returns its path
func writeKeysFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "api-keys")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o400))
	return path
}

// TestInitAuthn pins where the API keys come from: api.authn.keys and api.authn.keys_file,
// set as flags, in the config file or in the environment, the file's keys merged after the
// keys. Invalid or missing keys files and insecure keys fail the start
func TestInitAuthn(t *testing.T) {
	keysFile := writeKeysFile(t, "# rotated monthly\n"+testKeyB+"\n")

	tests := []struct {
		name     string
		config   string            // YAML config file
		set      map[string]any    // viper keys, as set by flags
		env      map[string]string // environment
		expected []string
		err      error
		errNot   string // the error must not contain this
	}{
		{name: "no keys"},
		{name: "keys", set: map[string]any{conf.APIAuthnKeys: []string{testKeyA}}, expected: []string{testKeyA}},
		{name: "keys file", set: map[string]any{conf.APIAuthnKeysFile: keysFile}, expected: []string{testKeyB}},
		{
			name:     "keys and keys file merged",
			set:      map[string]any{conf.APIAuthnKeys: []string{testKeyA}, conf.APIAuthnKeysFile: keysFile},
			expected: []string{testKeyA, testKeyB},
		},
		{
			name:     "keys and keys file from config file",
			config:   "api:\n  authn:\n    keys:\n      - " + testKeyA + "\n    keys_file: " + keysFile + "\n",
			expected: []string{testKeyA, testKeyB},
		},
		{name: "keys from env", env: map[string]string{"API_AUTHN_KEYS": testKeyA + "," + testKeyB}, expected: []string{testKeyA, testKeyB}},
		{name: "keys file from env", env: map[string]string{"API_AUTHN_KEYS_FILE": keysFile}, expected: []string{testKeyB}},
		{name: "missing keys file", set: map[string]any{conf.APIAuthnKeysFile: filepath.Join(t.TempDir(), "missing")}, err: os.ErrNotExist},
		{name: "empty keys file", set: map[string]any{conf.APIAuthnKeysFile: writeKeysFile(t, "# none yet\n")}, err: api.ErrNoKeysInFile},
		{name: "insecure key", set: map[string]any{conf.APIAuthnKeys: []string{"tooshort"}}, errNot: "tooshort"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			// the server command binds the flags that make the keys known to viper
			_, err := serverCommand()
			require.NoError(t, err)
			viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "__"))
			viper.AutomaticEnv()
			if tt.config != "" {
				viper.SetConfigType("yaml")
				require.NoError(t, viper.ReadConfig(strings.NewReader(tt.config)))
			}
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			for k, v := range tt.set {
				viper.Set(k, v)
			}

			authn, err := initAuthn()
			switch {
			case tt.err != nil:
				require.ErrorIs(t, err, tt.err)
				return
			case tt.errNot != "":
				require.Error(t, err)
				assert.NotContains(t, err.Error(), tt.errNot, "the error must not reveal the key")
				return
			}
			require.NoError(t, err)
			if tt.expected == nil {
				assert.Empty(t, authn.Keys)
				return
			}
			assert.Equal(t, tt.expected, authn.Keys)
		})
	}
}

func TestInitQuerier_UsesViperAndReturnsAPIClientQuerier(t *testing.T) {
	viper.Reset()

	// Prepare minimal valid API client config
	f, err := os.CreateTemp(t.TempDir(), "api-client-*.yaml")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	_, err = f.WriteString("host1:\n  addr: localhost:8145\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	viper.Set(conf.QuerierType, apiclient.Name)
	viper.Set(conf.QuerierConfig, f.Name())

	q, err := initQuerier(context.Background())
	require.NoError(t, err)
	require.NotNil(t, q)
	// confirm the concrete type
	_, ok := q.(*apiclient.APIClientQuerier)
	require.True(t, ok, "querier should be *APIClientQuerier")
}

func TestInitResolvers_AppendsFlagAndStringResolver(t *testing.T) {
	viper.Reset()

	// Ensure hosts struct exists on unmarshal; start with empty list
	viper.Set("hosts.resolvers", []map[string]string{})

	// Provide resolver via flags (type=string, config empty) and expect string resolver present
	viper.Set(conf.HostsResolverType, stringresolver.Type)
	viper.Set(conf.HostsResolverConfig, "")

	rm, err := initResolvers(context.Background())
	require.NoError(t, err)
	require.NotNil(t, rm)

	// Should have at least the string resolver registered
	r, ok := rm.Get(stringresolver.Type)
	require.True(t, ok)
	require.Implements(t, (*hosts.Resolver)(nil), r)
}

func TestInitAuthorizer_EmptyType_YieldsNoAuthorizer(t *testing.T) {
	viper.Reset()
	viper.Set(conf.APIAuthzType, "")
	viper.Set(conf.APIAuthzConfig, "")

	a, err := initAuthorizer(context.Background())
	require.NoError(t, err)
	require.Nil(t, a)
}

func TestInitAuthorizer_UnknownType_ReturnsErrorNamingType(t *testing.T) {
	viper.Reset()
	viper.Set(conf.APIAuthzType, "does-not-exist")
	viper.Set(conf.APIAuthzConfig, "")

	a, err := initAuthorizer(context.Background())
	require.Error(t, err)
	require.Nil(t, a)
	require.Contains(t, err.Error(), `"does-not-exist"`)
}

// TestInitAuthorizer_LegacySettings pins that authorizer.type and authorizer.config, set in the
// config file or the environment, fail with an error naming their api.authz replacement, also
// next to api.authz settings, so that they never leave queries unscoped
func TestInitAuthorizer_LegacySettings(t *testing.T) {
	headerConfig := filepath.Join(t.TempDir(), "header-authorizer.yaml")
	require.NoError(t, os.WriteFile(headerConfig, []byte("trusted: true\n"), 0o600))

	const (
		renameType   = "authorizer.type to api.authz.type (env AUTHORIZER_TYPE to API_AUTHZ_TYPE)"
		renameConfig = "authorizer.config to api.authz.config (env AUTHORIZER_CONFIG to API_AUTHZ_CONFIG)"
	)
	apiAuthz := "api:\n  authz:\n    type: header\n    config: " + headerConfig + "\n"

	tests := []struct {
		name       string
		config     string            // YAML config file
		env        map[string]string // environment
		renames    []string          // renames the error names; nil: no error
		authorizer bool              // an authorizer is built
	}{
		{name: "neither"},
		{name: "api.authz in config file", config: apiAuthz, authorizer: true},
		{name: "api.authz in env", env: map[string]string{"API_AUTHZ_TYPE": "header", "API_AUTHZ_CONFIG": headerConfig}, authorizer: true},
		{name: "authorizer.type in config file", config: "authorizer:\n  type: header\n", renames: []string{renameType}},
		{name: "AUTHORIZER_TYPE", env: map[string]string{"AUTHORIZER_TYPE": "header"}, renames: []string{renameType}},
		{name: "authorizer.config in config file", config: "authorizer:\n  config: " + headerConfig + "\n", renames: []string{renameConfig}},
		{name: "AUTHORIZER_CONFIG", env: map[string]string{"AUTHORIZER_CONFIG": headerConfig}, renames: []string{renameConfig}},
		{
			name:    "authorizer type and config in config file",
			config:  "authorizer:\n  type: header\n  config: " + headerConfig + "\n",
			renames: []string{renameType, renameConfig},
		},
		{name: "authorizer.type next to api.authz", config: apiAuthz + "authorizer:\n  type: header\n", renames: []string{renameType}},
		{name: "AUTHORIZER_CONFIG next to api.authz", config: apiAuthz, env: map[string]string{"AUTHORIZER_CONFIG": headerConfig}, renames: []string{renameConfig}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			// the server command binds the api.authz flags, as at startup
			_, err := serverCommand()
			require.NoError(t, err)
			viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "__"))
			viper.AutomaticEnv()
			if tt.config != "" {
				viper.SetConfigType("yaml")
				require.NoError(t, viper.ReadConfig(strings.NewReader(tt.config)))
			}
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			a, err := initAuthorizer(context.Background())
			if tt.renames != nil {
				require.ErrorIs(t, err, errLegacyAuthzSettings)
				assert.Nil(t, a)
				for _, rename := range tt.renames {
					assert.Contains(t, err.Error(), rename)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.authorizer, a != nil)
		})
	}
}

func TestInitQuerier_UnknownType_ReturnsError(t *testing.T) {
	viper.Reset()
	viper.Set(conf.QuerierType, "does-not-exist")
	viper.Set(conf.QuerierConfig, "")

	q, err := initQuerier(context.Background())
	require.Error(t, err)
	require.Nil(t, q)
}
