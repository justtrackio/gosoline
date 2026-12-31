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
	"github.com/justtrackio/gosoline/pkg/clock"
	"github.com/justtrackio/gosoline/pkg/http"
	logMocks "github.com/justtrackio/gosoline/pkg/log/mocks"
	metricMocks "github.com/justtrackio/gosoline/pkg/metric/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertLimitedResponse(t *testing.T, response *http.Response, status int, body string, truncated bool) {
	t.Helper()
	require.NotNil(t, response)
	assert.Equal(t, status, response.StatusCode)
	assert.Equal(t, body, string(response.Body))
	assert.Equal(t, truncated, response.BodyTruncated)
}

func TestClient_ResponseBodyLimit(t *testing.T) {
	const body = "abcdef"
	server := httptest.NewUnstartedServer(netHttp.HandlerFunc(func(w netHttp.ResponseWriter, r *netHttp.Request) {
		assert.Equal(t, 2, r.ProtoMajor)
		w.WriteHeader(netHttp.StatusBadRequest)
		_, err := io.WriteString(w, body)
		assert.NoError(t, err)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	logger := logMocks.NewLoggerMock(logMocks.WithMockAll, logMocks.WithTestingT(t))
	client := http.NewHttpClientWithInterfaces(logger, clock.Provider, metricMocks.NewWriterMockedAll(), resty.NewWithClient(server.Client()), false, time.Second, http.NewNopUrlValidator())
	for _, tc := range []struct {
		name      string
		limit     int64
		want      string
		truncated bool
	}{
		{"below limit", 7, body, false},
		{"exact limit", 6, body, false},
		{"above limit", 5, "abcde", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, err := client.Get(t.Context(), client.NewRequest().WithUrl(server.URL).WithResponseBodyLimit(tc.limit))
			require.NoError(t, err)
			assertLimitedResponse(t, response, netHttp.StatusBadRequest, tc.want, tc.truncated)
		})
	}

	response, err := client.Get(t.Context(), client.NewRequest().WithUrl(server.URL))
	require.NoError(t, err)
	assertLimitedResponse(t, response, netHttp.StatusBadRequest, body, false)
}

func TestClient_ResponseBodyLimitRejectsNegative(t *testing.T) {
	require.Error(t, http.NewRequest(nil).WithResponseBodyLimit(-1).GetError())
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

type responseBodySource struct {
	*strings.Reader
}

func (s responseBodySource) RoundTrip(*netHttp.Request) (*netHttp.Response, error) {
	return &netHttp.Response{
		StatusCode:    netHttp.StatusOK,
		Body:          io.NopCloser(s.Reader),
		ContentLength: int64(s.Len()),
	}, nil
}

type noContentTransport struct{}

func (noContentTransport) RoundTrip(*netHttp.Request) (*netHttp.Response, error) {
	return &netHttp.Response{StatusCode: netHttp.StatusNoContent}, nil
}

func TestClient_ResponseBodyLimitNilBody(t *testing.T) {
	rc := resty.New().SetTransport(noContentTransport{})
	logger := logMocks.NewLoggerMock(logMocks.WithMockAll, logMocks.WithTestingT(t))
	client := http.NewHttpClientWithInterfaces(logger, clock.Provider, metricMocks.NewWriterMockedAll(), rc, false, time.Second, http.NewNopUrlValidator())

	response, err := client.Get(t.Context(), client.NewRequest().WithUrl("https://example.test").WithResponseBodyLimit(1000))
	require.NoError(t, err)
	assertLimitedResponse(t, response, netHttp.StatusNoContent, "", false)
}

func TestClient_ResponseBodyLimitWrappedResty(t *testing.T) {
	body := strings.Repeat("x", 4096)
	source := responseBodySource{strings.NewReader(body)}
	wrapped := struct{ *resty.Client }{resty.New().SetTransport(source)}
	logger := logMocks.NewLoggerMock(logMocks.WithMockAll, logMocks.WithTestingT(t))
	client := http.NewHttpClientWithInterfaces(logger, clock.Provider, metricMocks.NewWriterMockedAll(), wrapped, false, time.Second, http.NewNopUrlValidator())

	response, err := client.Get(t.Context(), client.NewRequest().WithUrl("https://example.test").WithResponseBodyLimit(1000))
	require.NoError(t, err)
	assertLimitedResponse(t, response, netHttp.StatusOK, body[:1000], true)
	assert.Equal(t, 1001, len(body)-source.Len())
}

func TestClient_ResponseBodyLimitUnsupportedTransport(t *testing.T) {
	source := responseBodySource{strings.NewReader("complete")}
	// Hide GetClient to simulate an adapter exposing only the original interface.
	opaque := struct {
		*resty.Client
		GetClient struct{}
	}{Client: resty.New().SetTransport(source)}
	logger := logMocks.NewLoggerMock(logMocks.WithMockAll, logMocks.WithTestingT(t))
	client := http.NewHttpClientWithInterfaces(logger, clock.Provider, metricMocks.NewWriterMockedAll(), opaque, false, time.Second, http.NewNopUrlValidator())

	response, err := client.Get(t.Context(), client.NewRequest().WithUrl("https://example.test").WithResponseBodyLimit(3))
	require.ErrorContains(t, err, "does not support response body limits")
	assert.Nil(t, response)
	assert.Equal(t, len("complete"), source.Len())

	response, err = client.Get(t.Context(), client.NewRequest().WithUrl("https://example.test"))
	require.NoError(t, err)
	assertLimitedResponse(t, response, netHttp.StatusOK, "complete", false)
}

func TestClient_InvalidProxyDoesNotLogCredentials(t *testing.T) {
	logger := logMocks.NewLoggerMock(logMocks.WithTestingT(t))
	logger.EXPECT().Error(context.Background(), "invalid proxy URL").Once()
	client := http.NewHttpClientWithInterfaces(logger, clock.Provider, metricMocks.NewWriterMockedAll(), resty.New(), false, time.Second, http.NewNopUrlValidator())

	client.SetProxyUrl("http://user:secret@proxy.invalid:bad-port")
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

	client := getClient(t, 0, time.Second)
	path := filepath.Join(t.TempDir(), "download")
	request := client.NewRequest().WithUrl(server.URL).WithResponseBodyLimit(4).WithOutputFile(path)
	response, err := client.Get(t.Context(), request)
	require.NoError(t, err)
	assertLimitedResponse(t, response, netHttp.StatusOK, "", false)
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, body, string(contents))
}
