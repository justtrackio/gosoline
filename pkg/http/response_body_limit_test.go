package http_test

import (
	"compress/gzip"
	"context"
	"io"
	netHttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/clock"
	"github.com/justtrackio/gosoline/pkg/http"
	logMocks "github.com/justtrackio/gosoline/pkg/log/mocks"
	metricMocks "github.com/justtrackio/gosoline/pkg/metric/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func clientWithResponseBodyLimit(t *testing.T, limit int64) (http.Client, error) {
	t.Helper()
	config := cfg.New()
	require.NoError(t, config.Option(cfg.WithConfigSetting("http_client.default", map[string]any{
		"response_body_limit": limit,
		"request_timeout":     time.Second,
		"retry_count":         0,
	})))
	logger := logMocks.NewLoggerMock(logMocks.WithMockAll, logMocks.WithTestingT(t))

	return http.ProvideHttpClient(appctx.WithContainer(t.Context()), config, logger, "default")
}

func assertLimitedResponse(t *testing.T, response *http.Response, status int, body string, truncated bool) {
	t.Helper()
	require.NotNil(t, response)
	assert.Equal(t, status, response.StatusCode)
	assert.Equal(t, body, string(response.Body))
	assert.Equal(t, truncated, response.BodyTruncated)
}

func TestClient_ResponseBodyLimit(t *testing.T) {
	const body = "abcdef"
	server := httptest.NewServer(netHttp.HandlerFunc(func(w netHttp.ResponseWriter, _ *netHttp.Request) {
		w.WriteHeader(netHttp.StatusBadRequest)
		_, err := io.WriteString(w, body)
		assert.NoError(t, err)
	}))
	defer server.Close()

	unlimited := getClient(t, 0, time.Second)
	limited, err := clientWithResponseBodyLimit(t, 4)
	require.NoError(t, err)

	for _, tc := range []struct {
		name      string
		client    http.Client
		request   *http.Request
		want      string
		truncated bool
	}{
		{"disabled by default", unlimited, unlimited.NewRequest(), body, false},
		{"enable on request", unlimited, unlimited.NewRequest().WithResponseBodyLimit(5), "abcde", true},
		{"below limit", limited, limited.NewRequest().WithResponseBodyLimit(7), body, false},
		{"exact limit", limited, limited.NewRequest().WithResponseBodyLimit(6), body, false},
		{"lower limit", limited, limited.NewRequest().WithResponseBodyLimit(2), "ab", true},
		{"disable on request", limited, limited.NewRequest().WithResponseBodyLimit(0), body, false},
		{"client limit unchanged", limited, limited.NewRequest(), "abcd", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, err := tc.client.Get(t.Context(), tc.request.WithUrl(server.URL))
			require.NoError(t, err)
			assertLimitedResponse(t, response, netHttp.StatusBadRequest, tc.want, tc.truncated)
		})
	}
}

func TestClient_ResponseBodyLimitRejectsNegative(t *testing.T) {
	_, err := clientWithResponseBodyLimit(t, -1)
	require.Error(t, err)

	server := httptest.NewServer(netHttp.HandlerFunc(func(netHttp.ResponseWriter, *netHttp.Request) {
		t.Error("invalid request reached the server")
	}))
	defer server.Close()

	client := getClient(t, 0, time.Second)
	response, err := client.Get(t.Context(), client.NewRequest().WithUrl(server.URL).WithResponseBodyLimit(-1))
	require.Error(t, err)
	assert.Nil(t, response)
}

func TestClient_ResponseBodyLimitGzip(t *testing.T) {
	body := strings.Repeat("abcd", 1024)
	server := httptest.NewServer(netHttp.HandlerFunc(func(w netHttp.ResponseWriter, r *netHttp.Request) {
		assert.Equal(t, "gzip", r.Header.Get("Accept-Encoding"))
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(netHttp.StatusCreated)
		writer := gzip.NewWriter(w)
		_, err := io.WriteString(writer, body)
		assert.NoError(t, err)
		assert.NoError(t, writer.Close())
	}))
	defer server.Close()

	client := getClient(t, 0, time.Second)
	for _, tc := range []struct {
		name    string
		request *http.Request
	}{
		{"implicit gzip", client.NewRequest()},
		{"explicit gzip", client.NewRequest().WithHeader("Accept-Encoding", "gzip")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := tc.request.WithUrl(server.URL).WithResponseBodyLimit(128)
			response, err := client.Post(t.Context(), request)
			require.NoError(t, err)
			assertLimitedResponse(t, response, netHttp.StatusCreated, body[:128], true)
		})
	}
}

func TestClient_ResponseBodyLimitHTTP2(t *testing.T) {
	server := httptest.NewUnstartedServer(netHttp.HandlerFunc(func(w netHttp.ResponseWriter, r *netHttp.Request) {
		assert.Equal(t, 2, r.ProtoMajor)
		_, err := io.WriteString(w, "abcdef")
		assert.NoError(t, err)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	client := getClient(t, 0, time.Second, http.WithRootCAs(server.Client().Transport.(*netHttp.Transport).TLSClientConfig.RootCAs))
	response, err := client.Get(t.Context(), client.NewRequest().WithUrl(server.URL).WithResponseBodyLimit(3))
	require.NoError(t, err)
	assertLimitedResponse(t, response, netHttp.StatusOK, "abc", true)
}

func TestClient_ResponseBodyLimitDefaultTransport(t *testing.T) {
	server := httptest.NewServer(netHttp.HandlerFunc(func(w netHttp.ResponseWriter, _ *netHttp.Request) {
		_, err := io.WriteString(w, "abcdef")
		assert.NoError(t, err)
	}))
	defer server.Close()

	rc := resty.New()
	rc.GetClient().Transport = nil
	logger := logMocks.NewLoggerMock(logMocks.WithMockAll, logMocks.WithTestingT(t))
	client := http.NewHttpClientWithInterfaces(logger, clock.Provider, metricMocks.NewWriterMockedAll(), rc, false, time.Second, http.NewNopUrlValidator())
	response, err := client.Get(t.Context(), client.NewRequest().WithUrl(server.URL))
	require.NoError(t, err)
	assertLimitedResponse(t, response, netHttp.StatusOK, "abcdef", false)

	response, err = client.Get(t.Context(), client.NewRequest().WithUrl(server.URL).WithResponseBodyLimit(3))
	require.NoError(t, err)
	assertLimitedResponse(t, response, netHttp.StatusOK, "abc", true)
}

func TestClient_ResponseBodyLimitProxy(t *testing.T) {
	proxy := httptest.NewServer(netHttp.HandlerFunc(func(w netHttp.ResponseWriter, r *netHttp.Request) {
		assert.Equal(t, "http://example.invalid/", r.URL.String())
		_, err := io.WriteString(w, "proxied")
		assert.NoError(t, err)
	}))
	defer proxy.Close()

	client := getClient(t, 0, time.Second)
	client.SetProxyUrl(proxy.URL)
	for _, limit := range []int64{0, 3} {
		response, err := client.Get(t.Context(), client.NewRequest().WithUrl("http://example.invalid/").WithResponseBodyLimit(limit))
		require.NoError(t, err)
		if limit == 0 {
			assertLimitedResponse(t, response, netHttp.StatusOK, "proxied", false)
		} else {
			assertLimitedResponse(t, response, netHttp.StatusOK, "pro", true)
		}
	}
}

func TestClient_ResponseBodyLimitStreaming(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prefix  string
		timeout time.Duration
	}{
		{"close without draining", "abcde", time.Second},
		{"timeout before limit", "abc", 100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closed := make(chan struct{})
			release := make(chan struct{})
			server := httptest.NewServer(netHttp.HandlerFunc(func(w netHttp.ResponseWriter, r *netHttp.Request) {
				_, err := io.WriteString(w, tc.prefix)
				assert.NoError(t, err)
				assert.NoError(t, netHttp.NewResponseController(w).Flush())
				select {
				case <-r.Context().Done():
					close(closed)
				case <-release:
				}
			}))
			defer server.Close()
			defer close(release)

			client := getClient(t, 0, tc.timeout)
			request := client.NewRequest().WithUrl(server.URL).WithResponseBodyLimit(4)
			response, err := client.Get(t.Context(), request)
			if len(tc.prefix) < 4 {
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Nil(t, response)
			} else {
				require.NoError(t, err)
				assertLimitedResponse(t, response, netHttp.StatusOK, "abcd", true)
			}

			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("client left the unfinished response open")
			}
		})
	}
}

func TestClient_ResponseBodyLimitRetry(t *testing.T) {
	var attempts atomic.Int64
	server := httptest.NewServer(netHttp.HandlerFunc(func(w netHttp.ResponseWriter, _ *netHttp.Request) {
		body := "ok"
		if attempts.Add(1) == 1 {
			w.WriteHeader(netHttp.StatusBadGateway)
			body = "try again"
		}
		_, err := io.WriteString(w, body)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := getClient(t, 1, time.Second)
	client.AddRetryCondition(func(response *http.Response, err error) bool {
		require.NoError(t, err)
		if response.StatusCode == netHttp.StatusBadGateway {
			assertLimitedResponse(t, response, netHttp.StatusBadGateway, "try", true)

			return true
		}

		return false
	})

	request := client.NewRequest().WithUrl(server.URL).WithResponseBodyLimit(3)
	response, err := client.Get(t.Context(), request)
	require.NoError(t, err)
	assertLimitedResponse(t, response, netHttp.StatusOK, "ok", false)
	assert.Equal(t, int64(2), attempts.Load())
}

func TestClient_ResponseBodyLimitOutputFile(t *testing.T) {
	const body = "complete download"
	server := httptest.NewServer(netHttp.HandlerFunc(func(w netHttp.ResponseWriter, _ *netHttp.Request) {
		_, err := io.WriteString(w, body)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client, err := clientWithResponseBodyLimit(t, 4)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "download")
	request := client.NewRequest().WithUrl(server.URL).WithOutputFile(path)
	response, err := client.Get(t.Context(), request)
	require.NoError(t, err)
	assertLimitedResponse(t, response, netHttp.StatusOK, "", false)
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, body, string(contents))
}
