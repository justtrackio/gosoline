package ip

import (
	goHttp "net/http"
	"net/http/httptest"
	"testing"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/http"
	logMocks "github.com/justtrackio/gosoline/pkg/log/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIp2LocationClient_GetIpData(t *testing.T) {
	const sampleResponse = `{
		"ip": "8.8.8.8",
		"country_code": "US",
		"country_name": "United States of America",
		"region_name": "California",
		"city_name": "Mountain View",
		"latitude": 37.38605,
		"longitude": -122.08385,
		"zip_code": "94043",
		"time_zone": "-08:00",
		"asn": "15169",
		"as": "Google LLC",
		"is_proxy": false
	}`

	t.Run("keyless success", func(t *testing.T) {
		var gotAuth string
		var gotAccept string
		srv := httptest.NewServer(goHttp.HandlerFunc(func(w goHttp.ResponseWriter, r *goHttp.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotAccept = r.Header.Get("Accept")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(sampleResponse))
		}))
		defer srv.Close()

		ctx := appctx.WithContainer(t.Context())
		logger := logMocks.NewLoggerMock(logMocks.WithMockAll)
		config := cfg.New()
		httpClient, err := http.ProvideHttpClient(ctx, config, logger, "ip2LocationTest")
		require.NoError(t, err)

		client := &Ip2LocationClient{
			logger: logger,
			http:   httpClient,
			url:    srv.URL,
		}

		data, err := client.GetIpData(ctx)
		require.NoError(t, err)
		assert.Empty(t, gotAuth)
		assert.Equal(t, http.MimeTypeApplicationJson, gotAccept)
		assert.Equal(t, &Data{
			Ip:       "8.8.8.8",
			City:     "Mountain View",
			Region:   "California",
			Country:  "US",
			Loc:      "37.386050,-122.083850",
			Org:      "AS15169 Google LLC",
			Postal:   "94043",
			Timezone: "-08:00",
		}, data)
	})

	t.Run("authenticated with api key", func(t *testing.T) {
		var gotAuth string
		srv := httptest.NewServer(goHttp.HandlerFunc(func(w goHttp.ResponseWriter, r *goHttp.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(sampleResponse))
		}))
		defer srv.Close()

		ctx := appctx.WithContainer(t.Context())
		logger := logMocks.NewLoggerMock(logMocks.WithMockAll)
		config := cfg.New()
		httpClient, err := http.ProvideHttpClient(ctx, config, logger, "ip2LocationAuthTest")
		require.NoError(t, err)

		client := &Ip2LocationClient{
			logger: logger,
			http:   httpClient,
			url:    srv.URL,
			apiKey: "test-api-key",
		}

		data, err := client.GetIpData(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Bearer test-api-key", gotAuth)
		assert.Equal(t, "8.8.8.8", data.Ip)
	})

	t.Run("non-ok status", func(t *testing.T) {
		srv := httptest.NewServer(goHttp.HandlerFunc(func(w goHttp.ResponseWriter, _ *goHttp.Request) {
			w.WriteHeader(goHttp.StatusTooManyRequests)
		}))
		defer srv.Close()

		ctx := appctx.WithContainer(t.Context())
		logger := logMocks.NewLoggerMock(logMocks.WithMockAll)
		config := cfg.New()
		httpClient, err := http.ProvideHttpClient(ctx, config, logger, "ip2LocationErrTest")
		require.NoError(t, err)

		client := &Ip2LocationClient{
			logger: logger,
			http:   httpClient,
			url:    srv.URL,
		}

		data, err := client.GetIpData(ctx)
		assert.Nil(t, data)
		assert.ErrorContains(t, err, "received non-ok status from ip2location api: 429")
	})

	t.Run("empty body", func(t *testing.T) {
		srv := httptest.NewServer(goHttp.HandlerFunc(func(w goHttp.ResponseWriter, _ *goHttp.Request) {
			w.WriteHeader(goHttp.StatusOK)
		}))
		defer srv.Close()

		ctx := appctx.WithContainer(t.Context())
		logger := logMocks.NewLoggerMock(logMocks.WithMockAll)
		config := cfg.New()
		httpClient, err := http.ProvideHttpClient(ctx, config, logger, "ip2LocationEmptyTest")
		require.NoError(t, err)

		client := &Ip2LocationClient{
			logger: logger,
			http:   httpClient,
			url:    srv.URL,
		}

		data, err := client.GetIpData(ctx)
		assert.Nil(t, data)
		assert.ErrorContains(t, err, "ip2location response body is empty")
	})

	t.Run("api error payload", func(t *testing.T) {
		srv := httptest.NewServer(goHttp.HandlerFunc(func(w goHttp.ResponseWriter, _ *goHttp.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"error":{"error_code":10000,"error_message":"Invalid API key."}}`))
		}))
		defer srv.Close()

		ctx := appctx.WithContainer(t.Context())
		logger := logMocks.NewLoggerMock(logMocks.WithMockAll)
		config := cfg.New()
		httpClient, err := http.ProvideHttpClient(ctx, config, logger, "ip2LocationApiErrTest")
		require.NoError(t, err)

		client := &Ip2LocationClient{
			logger: logger,
			http:   httpClient,
			url:    srv.URL,
		}

		data, err := client.GetIpData(ctx)
		assert.Nil(t, data)
		assert.ErrorContains(t, err, "ip2location api error 10000: Invalid API key.")
	})

	t.Run("invalid json", func(t *testing.T) {
		srv := httptest.NewServer(goHttp.HandlerFunc(func(w goHttp.ResponseWriter, _ *goHttp.Request) {
			_, _ = w.Write([]byte("not-json"))
		}))
		defer srv.Close()

		ctx := appctx.WithContainer(t.Context())
		logger := logMocks.NewLoggerMock(logMocks.WithMockAll)
		config := cfg.New()
		httpClient, err := http.ProvideHttpClient(ctx, config, logger, "ip2LocationBadJsonTest")
		require.NoError(t, err)

		client := &Ip2LocationClient{
			logger: logger,
			http:   httpClient,
			url:    srv.URL,
		}

		data, err := client.GetIpData(ctx)
		assert.Nil(t, data)
		assert.ErrorContains(t, err, "error unmarshalling ip data from ip2location response")
	})
}

func TestNewIp2LocationClient_RegisteredInChain(t *testing.T) {
	ctx := appctx.WithContainer(t.Context())
	logger := logMocks.NewLoggerMock(logMocks.WithMockAll)
	config := cfg.New(map[string]any{
		configKey: map[string]any{
			"providers": []string{ProviderIp2Location, ProviderIpInfo},
			"ip2location": map[string]any{
				"api_key": "  my-key  ",
			},
		},
	})

	chain, err := newChainClient(ctx, config, logger)
	require.NoError(t, err)
	require.Len(t, chain.chain, 2)
	assert.Equal(t, ProviderIp2Location, chain.chain[0].name)

	client, ok := chain.chain[0].client.(*Ip2LocationClient)
	require.True(t, ok)
	assert.Equal(t, "my-key", client.apiKey)
	assert.Equal(t, ip2LocationUrl, client.url)
}
