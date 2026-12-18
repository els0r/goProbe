package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/viper"

	"github.com/els0r/goProbe/v4/cmd/global-query/pkg/conf"
	"github.com/els0r/goProbe/v4/pkg/api"
	"github.com/els0r/goProbe/v4/pkg/distributed"
	"github.com/els0r/goProbe/v4/pkg/distributed/authz"
	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/els0r/goProbe/v4/plugins"

	// internal plugin support
	_ "github.com/els0r/goProbe/v4/plugins/authorizer"
	_ "github.com/els0r/goProbe/v4/plugins/querier"
	_ "github.com/els0r/goProbe/v4/plugins/resolver"
	"github.com/els0r/goProbe/v4/plugins/resolver/stringresolver"
)

func initQuerier(ctx context.Context) (querier distributed.Querier, err error) {
	return plugins.InitQuerier(ctx,
		viper.GetString(conf.QuerierType),
		viper.GetString(conf.QuerierConfig),
	)
}

// initAuthorizer constructs the authorizer selected by api.authz.type. An empty type
// selects no authorizer (nil): queries then run unscoped
func initAuthorizer(ctx context.Context) (authz.Authorizer, error) {
	authorizerType := viper.GetString(conf.APIAuthzType)
	if authorizerType == "" {
		return nil, nil
	}
	return plugins.InitAuthorizer(ctx, authorizerType, viper.GetString(conf.APIAuthzConfig))
}

// initAuthn returns the API keys of api.authn.keys merged with those of api.authn.keys_file,
// validated. The keys file is read here, once at startup. Without keys, authentication is off
func initAuthn() (api.AuthnConfig, error) {
	var cfg struct {
		API struct {
			Authn api.AuthnConfig `mapstructure:"authn"`
		} `mapstructure:"api"`
	}
	if err := viper.Unmarshal(&cfg); err != nil {
		return api.AuthnConfig{}, fmt.Errorf("failed to parse API authentication config: %w", err)
	}
	authn := cfg.API.Authn
	if err := authn.LoadKeysFile(); err != nil {
		return api.AuthnConfig{}, fmt.Errorf("failed to load API keys: %w", err)
	}
	if err := authn.Validate(); err != nil {
		return api.AuthnConfig{}, fmt.Errorf("invalid API keys: %w", err)
	}
	return authn, nil
}

func initResolvers(ctx context.Context) (resolvers *hosts.ResolverMap, err error) {
	appCfg := &plugins.AppConfig{}
	if err := viper.Unmarshal(&appCfg); err != nil {
		return nil, err
	}

	appCfg.Hosts.Resolvers = append(appCfg.Hosts.Resolvers,
		// supports the flag values
		&plugins.ResolverConfig{
			Type:   viper.GetString(conf.HostsResolverType),
			Config: viper.GetString(conf.HostsResolverConfig),
		},
		// always register the string resolver
		&plugins.ResolverConfig{
			Type: stringresolver.Type,
		})

	return plugins.InitResolvers(ctx, appCfg.Hosts)
}
