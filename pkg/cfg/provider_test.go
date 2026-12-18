package cfg_test

import (
	"errors"
	"testing"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/stretchr/testify/require"
)

func TestConfigProvider(t *testing.T) {
	config := cfg.NewWithInterfaces(cfg.NewMemoryEnvProvider())
	provider := cfg.WithProvider("test", func(current cfg.Config, settings map[string]any) (map[string]any, error) {
		require.Same(t, config, current)
		require.Equal(t, map[string]any{"input": "name"}, settings)

		return map[string]any{"db.user": "short", "service": map[string]any{"password": "abc"}}, nil
	})
	document := cfg.WithConfigBytes([]byte(`{"$provider":"test","input":"name"}`), "json")
	require.NoError(t, config.Option(provider, document))
	require.False(t, config.IsSet("$provider"))
	require.False(t, config.IsSet("input"))
	user, err := config.GetString("db.user")
	require.NoError(t, err)
	require.Equal(t, "short", user)

	_, messages := captureDebugConfig(t, config)
	require.Contains(t, messages, "cfg db.user=short")
	require.Contains(t, messages, "cfg service.password=[REDACTED]")
	require.ErrorContains(t, config.Option(provider), "already registered")
	require.ErrorContains(t, cfg.New().Option(document), "unknown config provider")
}

func TestConfigProviderErrors(t *testing.T) {
	for _, value := range []string{"null", `""`, "12", "[test]"} {
		err := cfg.New().Option(cfg.WithConfigBytes([]byte("$provider: "+value), "yaml"))
		require.ErrorContains(t, err, "$provider must be a non-empty string")
	}

	config := cfg.New()
	failure := errors.New("lookup failed")
	err := config.Option(
		cfg.WithProvider("test", func(cfg.Config, map[string]any) (map[string]any, error) {
			return map[string]any{"partial": "result"}, failure
		}),
		cfg.WithConfigBytes([]byte("$provider: test"), "yaml"),
	)
	require.ErrorIs(t, err, failure)
	require.Empty(t, config.AllSettings())
}
