package http_test

import (
	"context"
	"net"
	netHttp "net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/http"
	logMocks "github.com/justtrackio/gosoline/pkg/log/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewHttpClientWithSettings(t *testing.T) {
	settings, err := http.UnmarshalClientSettings(cfg.New(), "default")
	require.NoError(t, err)
	settings.RequestTimeout = 100 * time.Millisecond
	settings.TransportSettings.DialerSettings.Timeout = 20 * time.Millisecond

	tests := []struct {
		name     string
		invalid  bool
		settings *http.Settings
		options  []http.Option
		request  time.Duration
		dial     time.Duration
	}{
		{name: "configuration without settings", request: 30 * time.Millisecond, dial: 40 * time.Millisecond},
		{
			name: "settings override configuration and environment", settings: &settings,
			request: settings.RequestTimeout, dial: settings.TransportSettings.DialerSettings.Timeout,
		},
		{
			name: "settings bypass invalid configuration", invalid: true, settings: &settings,
			request: settings.RequestTimeout, dial: settings.TransportSettings.DialerSettings.Timeout,
		},
		{name: "zero settings preserved", settings: &http.Settings{}},
		{name: "dialer options apply after settings", settings: &settings, options: []http.Option{
			http.WithDialerTimeout(10 * time.Millisecond),
		}, request: settings.RequestTimeout, dial: 10 * time.Millisecond},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := map[string]string{
				"HTTP_CLIENT_NAMED_REQUEST_TIMEOUT": "30ms", "HTTP_CLIENT_NAMED_TRANSPORT_DIALER_TIMEOUT": "40ms",
			}
			if tt.invalid {
				env["HTTP_CLIENT_NAMED_REQUEST_TIMEOUT"] = "invalid"
			}
			config := cfg.NewWithInterfaces(cfg.NewMemoryEnvProvider(env), map[string]any{
				"http_client": map[string]any{
					"default": map[string]any{
						"request_timeout": "10ms", "transport": map[string]any{"dialer": map[string]any{"timeout": "15ms"}},
					},
					"named": map[string]any{
						"request_timeout": "20ms", "transport": map[string]any{"dialer": map[string]any{"timeout": "25ms"}},
					},
				},
			})
			require.NoError(t, config.Option(cfg.WithEnvKeyReplacer(cfg.DefaultEnvKeyReplacer)))
			logger := logMocks.NewLoggerMock(logMocks.WithMockAll, logMocks.WithTestingT(t))
			options := tt.options
			options = append(options, http.WithDialerOption(func(dialer *net.Dialer) error {
				assert.Equal(t, tt.dial, dialer.Timeout)

				return nil
			}))
			clientCtx := appctx.WithContainer(t.Context())
			var client http.Client
			var err error
			if tt.settings == nil {
				client, err = http.ProvideHttpClient(clientCtx, config, logger, "named", options...)
			} else {
				client, err = http.NewHttpClientWithSettings(clientCtx, config, logger, "named", *tt.settings, options...)
				require.NoError(t, err)
				other, otherErr := http.NewHttpClientWithSettings(clientCtx, config, logger, "named", *tt.settings, options...)
				require.NoError(t, otherErr)
				assert.NotSame(t, client, other)
			}
			require.NoError(t, err)

			server := httptest.NewServer(netHttp.HandlerFunc(func(_ netHttp.ResponseWriter, r *netHttp.Request) {
				<-r.Context().Done()
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			start := time.Now()
			_, err = client.Get(ctx, client.NewRequest().WithUrl(server.URL))
			require.ErrorIs(t, err, context.DeadlineExceeded)
			if tt.request == 0 {
				assert.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
			} else {
				assert.NoError(t, ctx.Err())
				assert.GreaterOrEqual(t, time.Since(start), tt.request-5*time.Millisecond)
			}
		})
	}
}
