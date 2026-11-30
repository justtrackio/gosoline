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

func TestClientDefaultTimeoutPrecedence(t *testing.T) {
	tests := []struct {
		name    string
		named   map[string]any
		env     map[string]string
		options []http.Option
		request time.Duration
		dial    time.Duration
	}{
		{name: "global defaults", request: 500 * time.Millisecond, dial: 400 * time.Millisecond},
		{name: "supplied defaults", options: []http.Option{
			http.WithDefaultRequestTimeout(100 * time.Millisecond), http.WithDefaultDialerTimeout(20 * time.Millisecond),
		}, request: 100 * time.Millisecond, dial: 20 * time.Millisecond},
		{name: "named configuration", named: map[string]any{
			"request_timeout": "200ms", "transport": map[string]any{"dialer": map[string]any{"timeout": "30ms"}},
		}, options: []http.Option{
			http.WithDefaultRequestTimeout(100 * time.Millisecond), http.WithDefaultDialerTimeout(20 * time.Millisecond),
		}, request: 200 * time.Millisecond, dial: 30 * time.Millisecond},
		{name: "environment", named: map[string]any{
			"request_timeout": "200ms", "transport": map[string]any{"dialer": map[string]any{"timeout": "30ms"}},
		}, env: map[string]string{
			"HTTP_CLIENT_NAMED_REQUEST_TIMEOUT": "300ms", "HTTP_CLIENT_NAMED_TRANSPORT_DIALER_TIMEOUT": "40ms",
		}, options: []http.Option{
			http.WithDefaultRequestTimeout(100 * time.Millisecond), http.WithDefaultDialerTimeout(20 * time.Millisecond),
		}, request: 300 * time.Millisecond, dial: 40 * time.Millisecond},
		{name: "last default wins", options: []http.Option{
			http.WithDefaultRequestTimeout(200 * time.Millisecond), http.WithDefaultDialerTimeout(30 * time.Millisecond),
			http.WithDefaultRequestTimeout(100 * time.Millisecond), http.WithDefaultDialerTimeout(20 * time.Millisecond),
		}, request: 100 * time.Millisecond, dial: 20 * time.Millisecond},
		{name: "explicit zero", options: []http.Option{
			http.WithDefaultRequestTimeout(0), http.WithDefaultDialerTimeout(0),
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := cfg.NewWithInterfaces(cfg.NewMemoryEnvProvider(tt.env), map[string]any{
				"http_client": map[string]any{
					"default": map[string]any{
						"request_timeout": "500ms", "transport": map[string]any{"dialer": map[string]any{"timeout": "400ms"}},
					},
					"named": tt.named,
				},
			})
			require.NoError(t, config.Option(cfg.WithEnvKeyReplacer(cfg.DefaultEnvKeyReplacer)))
			logger := logMocks.NewLoggerMock(logMocks.WithMockAll, logMocks.WithTestingT(t))
			options := tt.options
			options = append(options, http.WithDialerOption(func(dialer *net.Dialer) error {
				assert.Equal(t, tt.dial, dialer.Timeout)

				return nil
			}))
			client, err := http.ProvideHttpClient(appctx.WithContainer(t.Context()), config, logger, "named", options...)
			require.NoError(t, err)
			settings, err := http.UnmarshalClientSettings(config, "named")
			require.NoError(t, err)
			assert.Equal(t, tt.request, settings.RequestTimeout)

			if tt.request == 0 {
				return
			}

			server := httptest.NewServer(netHttp.HandlerFunc(func(_ netHttp.ResponseWriter, r *netHttp.Request) {
				<-r.Context().Done()
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			start := time.Now()
			_, err = client.Get(ctx, client.NewRequest().WithUrl(server.URL))
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.InDelta(t, tt.request.Seconds(), time.Since(start).Seconds(), 0.08)
			assert.NoError(t, ctx.Err())
		})
	}
}
