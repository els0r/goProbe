package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/els0r/goProbe/v4/cmd/goQuery/pkg/conf"
	"github.com/spf13/viper"
)

// queryServerTokenEnv is the environment variable the query server token is read from
const queryServerTokenEnv = "QUERY_SERVER_TOKEN"

// maxTokenFileBytes bounds the size of the token file. It leaves ample room for large
// tokens such as JWTs, while a file named by mistake isn't read into memory as a whole
const maxTokenFileBytes = 64 << 10

// queryServerToken returns the Bearer token presented to the query server, taken from exactly
// one of the token file, the config file's token key and the environment. An empty token
// denotes that no credential is presented
func queryServerToken() (string, error) {
	// the token has no flag, so that it never shows in the process list
	var (
		configToken = viper.GetString(conf.QueryServerToken)
		envToken    = os.Getenv(queryServerTokenEnv)
		tokenFile   = viper.GetString(conf.QueryServerTokenFile)
	)

	var sources []string
	for _, source := range []struct{ name, value string }{
		{conf.QueryServerTokenFile, tokenFile},
		{conf.QueryServerToken, configToken},
		{queryServerTokenEnv, envToken},
	} {
		if source.value != "" {
			sources = append(sources, source.name)
		}
	}
	if len(sources) > 1 {
		return "", fmt.Errorf("the query server token must be set by only one of %s, %s and %s, got %s",
			conf.QueryServerTokenFile, conf.QueryServerToken, queryServerTokenEnv, strings.Join(sources, ", "))
	}

	switch {
	case configToken != "":
		return configToken, nil
	case envToken != "":
		return envToken, nil
	case tokenFile == "":
		return "", nil
	}

	content, err := readTokenFile(tokenFile)
	if err != nil {
		return "", fmt.Errorf("failed to read query server token: %w", err)
	}
	token := strings.TrimSpace(string(content))
	if token == "" {
		return "", errors.New("query server token file " + tokenFile + " is empty")
	}
	return token, nil
}

// readTokenFile reads the token file, refusing files larger than maxTokenFileBytes
func readTokenFile(path string) (content []byte, err error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, f.Close())
	}()

	content, err = io.ReadAll(io.LimitReader(f, maxTokenFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxTokenFileBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, maxTokenFileBytes)
	}
	return content, nil
}
