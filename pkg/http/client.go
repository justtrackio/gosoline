package http

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	netUrl "net/url"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aws/aws-xray-sdk-go/v2/xray"
	httpHeaders "github.com/go-http-utils/headers"
	"github.com/go-resty/resty/v2"
	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/clock"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/metric"
	"github.com/justtrackio/gosoline/pkg/tracing"
)

const (
	metricNamespace = "http.client"

	DeleteRequest  = "DELETE"
	GetRequest     = "GET"
	PostRequest    = "POST"
	PutRequest     = "PUT"
	PatchRequest   = "PATCH"
	OptionsRequest = "OPTIONS"
	// metricRequestDuration records request latency; independent counters report request starts and completions.
	metricRequestDuration         = "request.duration"
	metricClientRequests          = "requests"
	metricClientCompletedRequests = "completed.requests"

	dimensionMethod          = "request.method"
	dimensionStatusCode      = "response.status_code"
	dimensionStatusClass     = "response.status_class"
	errorTypeRequestCanceled = "request_canceled"
	errorTypeRequestFailed   = "request_failed"
)

func init() {
	metric.RegisterHelp(metricNamespace, metricRequestDuration, "duration of an HTTP client request")
	metric.RegisterHelp(metricNamespace, metricClientRequests, "HTTP client requests started")
	metric.RegisterHelp(metricNamespace, metricClientCompletedRequests, "HTTP client requests completed, by response status and error type")
}

//go:generate go run github.com/vektra/mockery/v2 --name Client

// Client returns HTTP responses, including error status codes, without an error.
// If a retry delay cannot fit within a live request context, the last received
// HTTP response is returned instead of retrying. Context and transport failures
// are returned as errors.
type Client interface {
	Delete(ctx context.Context, request *Request) (*Response, error)
	Get(ctx context.Context, request *Request) (*Response, error)
	Patch(ctx context.Context, request *Request) (*Response, error)
	Post(ctx context.Context, request *Request) (*Response, error)
	Put(ctx context.Context, request *Request) (*Response, error)
	SetTimeout(timeout time.Duration)
	SetUserAgent(ua string)
	SetProxyUrl(p string)
	SetCookies(cs []*http.Cookie)
	SetCookie(c *http.Cookie)
	SetRedirectValidator(allowRequest func(request *http.Request) bool)
	AddRetryCondition(f RetryConditionFunc)
	NewRequest() *Request
	NewJsonRequest() *Request
	NewXmlRequest() *Request
}

type RetryConditionFunc func(*Response, error) bool

type Response struct {
	Body            []byte
	BodyTruncated   bool // Body contains only the requested prefix, not a complete payload.
	Header          http.Header
	Cookies         []*http.Cookie
	StatusCode      int
	RequestDuration time.Duration
	TotalDuration   *time.Duration
}

type headers map[string]string

type client struct {
	logger            log.Logger
	clock             clock.Clock
	defaultHeaders    headers
	http              restyClient
	metricWriter      metric.Writer
	forwardTraceId    bool
	redirectValidator func(request *http.Request) bool
	requestTimeout    time.Duration
	responseBodyLimit int64
	transport         *http.Transport
	urlValidator      UrlValidator
}

type Settings struct {
	DisableCookies         bool                   `cfg:"disable_cookies" default:"false"`
	FollowRedirects        bool                   `cfg:"follow_redirects" default:"true"`
	RequestTimeout         time.Duration          `cfg:"request_timeout" default:"30s"`
	ResponseBodyLimit      int64                  `cfg:"response_body_limit" default:"0" validate:"min=0"`
	RetryCount             int                    `cfg:"retry_count" default:"5"`
	RetryAfterSettings     RetryAfterSettings     `cfg:"retry_after"`
	RetryMaxWaitTime       time.Duration          `cfg:"retry_max_wait_time" default:"2000ms"`
	RetryResetReaders      bool                   `cfg:"retry_reset_readers" default:"true"`
	RetryWaitTime          time.Duration          `cfg:"retry_wait_time" default:"100ms"`
	CircuitBreakerSettings CircuitBreakerSettings `cfg:"circuit_breaker"`
	TransportSettings      TransportSettings      `cfg:"transport"`
	TracingSettings        TracingSettings        `cfg:"tracing"`
	UrlValidationSettings  UrlValidationSettings  `cfg:"url_validation"`
}

type TransportSettings struct {
	// TLSHandshakeTimeout specifies the maximum amount of time to
	// wait for a TLS handshake. Zero means no timeout.
	TLSHandshakeTimeout time.Duration `cfg:"tls_handshake_timeout" default:"10s"`

	// InsecureSkipVerify controls whether the http client verifies
	// the server's TLS certificates. If true, certificate expiry,
	// hostname matching and unknown certificate authorities are all
	// ignored, which exposes the connection to man-in-the-middle
	// attacks.
	//
	// WARNING: Only enable this in development or test environments,
	// or against trusted networks with self-signed certificates.
	InsecureSkipVerify bool `cfg:"insecure_skip_verify" default:"false"`

	// DisableKeepAlives, if true, disables HTTP keep-alives and
	// will only use the connection to the server for a single
	// HTTP request.
	//
	// This is unrelated to the similarly named TCP keep-alives.
	DisableKeepAlives bool `cfg:"disable_keep_alives" default:"false"`

	// DisableCompression, if true, prevents the Transport from
	// requesting compression with an "Accept-Encoding: gzip"
	// request header when the Request contains no existing
	// Accept-Encoding value. If the Transport requests gzip on
	// its own and gets a gzipped response, it's transparently
	// decoded in the Response.Body. However, if the user
	// explicitly requested gzip it is not automatically
	// uncompressed.
	DisableCompression bool `cfg:"disable_compression" default:"false"`

	// MaxIdleConns controls the maximum number of idle (keep-alive)
	// connections across all hosts. Zero means no limit.
	MaxIdleConns int `cfg:"max_idle_conns" default:"100"`

	// MaxIdleConnsPerHost, if non-zero, controls the maximum idle
	// (keep-alive) connections to keep per-host. If zero,
	// GOMAXPROCS+1 is used.
	MaxIdleConnsPerHost int `cfg:"max_idle_conns_per_host" default:"0"`

	// MaxConnsPerHost optionally limits the total number of
	// connections per host, including connections in the dialing,
	// active, and idle states. On limit violation, dials will block.
	//
	// Zero means no limit.
	MaxConnsPerHost int `cfg:"max_conns_per_host" default:"0"`

	// IdleConnTimeout is the maximum amount of time an idle
	// (keep-alive) connection will remain idle before closing
	// itself.
	// Zero means no limit.
	IdleConnTimeout time.Duration `cfg:"idle_conn_timeout" default:"90s"`

	// ResponseHeaderTimeout, if non-zero, specifies the amount of
	// time to wait for a server's response headers after fully
	// writing the request (including its body, if any). This
	// time does not include the time to read the response body.
	ResponseHeaderTimeout time.Duration `cfg:"response_header_timeout" default:"0s"`

	// ExpectContinueTimeout, if non-zero, specifies the amount of
	// time to wait for a server's first response headers after fully
	// writing the request headers if the request has an
	// "Expect: 100-continue" header. Zero means no timeout and
	// causes the body to be sent immediately, without
	// waiting for the server to approve.
	// This time does not include the time to send the request header.
	ExpectContinueTimeout time.Duration `cfg:"expect_continue_timeout" default:"1s"`

	// MaxResponseHeaderBytes specifies a limit on how many
	// response bytes are allowed in the server's response
	// header.
	//
	// Zero means to use a default limit.
	MaxResponseHeaderBytes int64 `cfg:"max_response_header_bytes" default:"0"`

	// WriteBufferSize specifies the size of the write buffer used
	// when writing to the transport.
	// If zero, a default (currently 4KB) is used.
	WriteBufferSize int `cfg:"write_buffer_size" default:"0"`

	// ReadBufferSize specifies the size of the read buffer used
	// when reading from the transport.
	// If zero, a default (currently 4KB) is used.
	ReadBufferSize int `cfg:"read_buffer_size" default:"0"`

	// DialerSettings govern how we establish a TCP connection
	// to the remote host after resolving its IP.
	DialerSettings DialerSettings `cfg:"dialer"`

	// ResolverSettings govern how we resolve the IP of the
	// remote host.
	ResolverSettings ResolverSettings `cfg:"resolver"`
}

type DialerSettings struct {
	// KeepAlive specifies the interval between keep-alive
	// probes for an active network connection.
	// If zero, keep-alive probes are sent with a default value
	// (currently 15 seconds), if supported by the protocol and operating
	// system. Network protocols or operating systems that do
	// not support keep-alives ignore this field.
	// If negative, keep-alive probes are disabled.
	KeepAlive time.Duration `cfg:"keep_alive" default:"30s"`

	// Timeout is the maximum amount of time a dial will wait for
	// a connection to complete. If Deadline is also set, it may fail
	// earlier.
	//
	// The default is a 30 seconds timeout.
	//
	// When using TCP and dialing a host name with multiple IP
	// addresses, the timeout may be divided between them.
	//
	// With or without a timeout, the operating system may impose
	// its own earlier timeout. For instance, TCP timeouts are
	// often around 3 minutes.
	Timeout time.Duration `cfg:"timeout" default:"30s"`

	// FallbackDelay specifies the length of time to wait before
	// spawning an RFC 6555 Fast Fallback connection. That is, this
	// is the amount of time to wait for IPv6 to succeed before
	// assuming that IPv6 is misconfigured and falling back to
	// IPv4.
	//
	// If zero, a default delay of 300ms is used.
	// A negative value disables Fast Fallback support.
	FallbackDelay time.Duration `cfg:"fallback_delay" default:"0s"`
}

type ResolverSettings struct {
	// KeepAlive specifies the interval between keep-alive
	// probes for an active network connection.
	// If zero, keep-alive probes are sent with a default value
	// (currently 15 seconds), if supported by the protocol and operating
	// system. Network protocols or operating systems that do
	// not support keep-alives ignore this field.
	// If negative, keep-alive probes are disabled.
	KeepAlive time.Duration `cfg:"keep_alive" default:"30s"`

	// Timeout is the maximum amount of time a dial will wait for
	// a connection to complete. If Deadline is also set, it may fail
	// earlier.
	//
	// The default is a 30 seconds timeout.
	//
	// When using TCP and dialing a host name with multiple IP
	// addresses, the timeout may be divided between them.
	//
	// With or without a timeout, the operating system may impose
	// its own earlier timeout. For instance, TCP timeouts are
	// often around 3 minutes.
	Timeout time.Duration `cfg:"timeout" default:"30s"`

	// DnsServers allow you to specify a set of DNS servers to use
	// instead of using the system defaults. Setting this allows
	// you to avoid resolving internal hostnames (for example, when
	// running inside a cloud environment).
	//
	// Syntax can be either an IP address (8.8.8.8) or an IP address
	// followed by a port number (8.8.8.8:53).
	DnsServers []string `cfg:"dns_servers"`
}

type TracingSettings struct {
	ForwardTraceId  bool                    `cfg:"forward_trace_id" default:"false"`
	Instrumentation InstrumentationSettings `cfg:"instrumentation"`
}

type InstrumentationSettings struct {
	Enabled bool `cfg:"enabled" default:"false"`
}

// UrlValidationSettings controls whether the client validates the urls it is
// asked to fetch. When enabled, every request (and every redirect it follows)
// is checked to not point at an internal address, and the connection is made
// to the exact ip addresses the host resolved to at validation time.
type UrlValidationSettings struct {
	Enabled bool `cfg:"enabled" default:"false"`
}

func ProvideHttpClient(ctx context.Context, config cfg.Config, logger log.Logger, name string, options ...Option) (Client, error) {
	type httpClientName string

	return appctx.Provide(ctx, httpClientName(name), func() (Client, error) {
		return newHttpClient(ctx, config, logger, name, options)
	})
}

func newHttpClient(ctx context.Context, config cfg.Config, logger log.Logger, name string, options []Option) (Client, error) {
	metricWriter := metric.NewWriter(metricNamespace)
	tracer, err := tracing.ProvideInstrumentor(ctx, config, logger)
	if err != nil {
		return nil, err
	}
	settings, err := UnmarshalClientSettings(config, name)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal client settings: %w", err)
	}

	if settings.TransportSettings.InsecureSkipVerify {
		logger.Warn(
			ctx,
			"http client %s is configured with transport.insecure_skip_verify=true: TLS certificate verification is disabled, use with care",
			name,
		)
	}

	clientOptions, dialerOptions, transportOptions := partitionOptions(options)

	restyClient, err := newRestyClient(settings, dialerOptions, transportOptions)
	if err != nil {
		return nil, fmt.Errorf("failed to create resty client: %w", err)
	}

	urlValidator := NewNopUrlValidator()
	if settings.UrlValidationSettings.Enabled {
		urlValidator = NewUrlValidator()
	}

	client := buildHttpClientWithInterfaces(
		logger,
		clock.Provider,
		metricWriter,
		restyClient,
		settings.TracingSettings.ForwardTraceId,
		settings.RequestTimeout,
		urlValidator,
	)

	client.responseBodyLimit = settings.ResponseBodyLimit

	// Keep the underlying transport available to SetProxyUrl before tracing wraps it.
	if settings.TracingSettings.Instrumentation.Enabled {
		restyClient.SetTransport(tracer.HttpClient(restyClient.GetClient()).Transport)
	}

	if settings.FollowRedirects {
		restyClient.SetRedirectPolicy(
			resty.FlexibleRedirectPolicy(10),
			resty.RedirectPolicyFunc(client.validateRedirect),
		)
	} else {
		restyClient.SetRedirectPolicy(resty.RedirectPolicyFunc(func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}))
	}

	for _, option := range clientOptions {
		if err := option(client); err != nil {
			return nil, err
		}
	}

	result := Client(client)
	if settings.CircuitBreakerSettings.Enabled {
		result = NewCircuitBreakerClientWithInterfaces(client, logger, clock.Provider, name, settings.CircuitBreakerSettings)
	}

	return result, nil
}

func newRestyClient(
	settings Settings,
	dialerOptions []DialerOption,
	transportOptions []TransportOption,
) (*resty.Client, error) {
	var httpClient *resty.Client
	if settings.DisableCookies {
		httpClient = resty.NewWithClient(&http.Client{})
	} else {
		httpClient = resty.New()
	}

	dialer := &net.Dialer{
		Timeout:       settings.TransportSettings.DialerSettings.Timeout,
		KeepAlive:     settings.TransportSettings.DialerSettings.KeepAlive,
		FallbackDelay: settings.TransportSettings.DialerSettings.FallbackDelay,
		Resolver:      settings.TransportSettings.ResolverSettings.GetResolver(),
	}

	for _, dialerOption := range dialerOptions {
		if err := dialerOption(dialer); err != nil {
			return nil, err
		}
	}

	if settings.TransportSettings.MaxIdleConnsPerHost == 0 {
		settings.TransportSettings.MaxIdleConnsPerHost = runtime.GOMAXPROCS(0) + 1
	}

	transport := &http.Transport{
		Proxy:                  http.ProxyFromEnvironment,
		DialContext:            dialValidated(dialer.DialContext),
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    settings.TransportSettings.TLSHandshakeTimeout,
		DisableKeepAlives:      settings.TransportSettings.DisableKeepAlives,
		DisableCompression:     settings.TransportSettings.DisableCompression,
		MaxIdleConns:           settings.TransportSettings.MaxIdleConns,
		MaxIdleConnsPerHost:    settings.TransportSettings.MaxIdleConnsPerHost,
		MaxConnsPerHost:        settings.TransportSettings.MaxConnsPerHost,
		IdleConnTimeout:        settings.TransportSettings.IdleConnTimeout,
		ResponseHeaderTimeout:  settings.TransportSettings.ResponseHeaderTimeout,
		ExpectContinueTimeout:  settings.TransportSettings.ExpectContinueTimeout,
		MaxResponseHeaderBytes: settings.TransportSettings.MaxResponseHeaderBytes,
		WriteBufferSize:        settings.TransportSettings.WriteBufferSize,
		ReadBufferSize:         settings.TransportSettings.ReadBufferSize,
	}

	if settings.TransportSettings.InsecureSkipVerify {
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true,
		}
	}

	for _, transportOption := range transportOptions {
		if err := transportOption(transport); err != nil {
			return nil, err
		}
	}

	httpClient.SetRetryCount(settings.RetryCount)
	httpClient.SetTimeout(settings.RequestTimeout)
	httpClient.SetRetryWaitTime(settings.RetryWaitTime)
	httpClient.SetRetryMaxWaitTime(getRetryMaxWaitTime(settings))
	httpClient.SetRetryAfter(newRetryAfterFunc(settings))
	httpClient.SetRetryResetReaders(settings.RetryResetReaders)
	httpClient.SetTransport(transport)

	return httpClient, nil
}

func (s ResolverSettings) GetResolver() *net.Resolver {
	resolverDialer := &net.Dialer{
		Timeout:   s.Timeout,
		KeepAlive: s.KeepAlive,
	}

	var nextDnsServer atomic.Int64

	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if len(s.DnsServers) == 0 {
				return resolverDialer.DialContext(ctx, "udp", address)
			}

			i := nextDnsServer.Add(1)
			dnsServer := s.DnsServers[int(i)%len(s.DnsServers)]
			// add the port number if needed
			if !strings.ContainsRune(dnsServer, ':') {
				dnsServer = fmt.Sprintf("%s:53", dnsServer)
			}

			return resolverDialer.DialContext(ctx, "udp", dnsServer)
		},
	}
}

func NewHttpClientWithInterfaces(
	logger log.Logger,
	clock clock.Clock,
	metricWriter metric.Writer,
	httpClient restyClient,
	forwardTraceId bool,
	requestTimeout time.Duration,
	urlValidator UrlValidator,
) Client {
	return buildHttpClientWithInterfaces(logger, clock, metricWriter, httpClient, forwardTraceId, requestTimeout, urlValidator)
}

func buildHttpClientWithInterfaces(
	logger log.Logger,
	clock clock.Clock,
	metricWriter metric.Writer,
	httpClient restyClient,
	forwardTraceId bool,
	requestTimeout time.Duration,
	urlValidator UrlValidator,
) *client {
	var transport *http.Transport
	if rc, ok := httpClient.(*resty.Client); ok {
		transport = installResponseBodyLimit(rc)
	}

	return &client{
		transport:      transport,
		logger:         logger,
		clock:          clock,
		defaultHeaders: make(headers),
		http:           httpClient,
		metricWriter:   metricWriter,
		forwardTraceId: forwardTraceId,
		redirectValidator: func(_ *http.Request) bool {
			return true
		},
		requestTimeout: requestTimeout,
		urlValidator:   urlValidator,
	}
}

func (c *client) NewRequest() *Request {
	return &Request{
		queryParams:    netUrl.Values{},
		restyRequest:   c.http.NewRequest(),
		url:            &netUrl.URL{},
		forwardTraceId: c.forwardTraceId,
	}
}

func (c *client) NewJsonRequest() *Request {
	return c.NewRequest().WithHeader(httpHeaders.Accept, MimeTypeApplicationJson)
}

func (c *client) NewXmlRequest() *Request {
	return c.NewRequest().WithHeader(httpHeaders.Accept, MimeTypeApplicationXml)
}

func (c *client) SetCookie(hc *http.Cookie) {
	c.http.SetCookie(hc)
}

func (c *client) SetCookies(cs []*http.Cookie) {
	c.http.SetCookies(cs)
}

func (c *client) SetTimeout(timeout time.Duration) {
	c.http.SetTimeout(timeout)
}

func (c *client) SetUserAgent(ua string) {
	c.defaultHeaders[httpHeaders.UserAgent] = ua
}

func (c *client) SetProxyUrl(p string) {
	// Resty's SetProxy only accepts an unwrapped *http.Transport.
	if c.transport == nil {
		c.http.SetProxy(p)

		return
	}

	proxy, err := netUrl.Parse(p)
	if err != nil {
		c.logger.Error(context.Background(), "invalid proxy URL: %w", err)

		return
	}
	c.transport.Proxy = http.ProxyURL(proxy)
}

func (c *client) AddRetryCondition(f RetryConditionFunc) {
	c.http.AddRetryCondition(func(r *resty.Response, e error) bool {
		conditionResult := f(buildResponse(r, nil), e)
		if conditionResult {
			c.logger.Warn(r.Request.Context(), "retry attempt %d for request %s", r.Request.Attempt, r.Request.URL)
		}

		return conditionResult
	})
}

func (c *client) SetRedirectValidator(allowRequest func(request *http.Request) bool) {
	c.redirectValidator = allowRequest
}

func (c *client) validateRedirect(request *http.Request, _ []*http.Request) error {
	if !c.redirectValidator(request) {
		return fmt.Errorf("the redirect to %s is not allowed by the redirect validator", request.URL)
	}

	fixedEntry, ok := getFixedDialerEntry(request.Context())
	if !ok {
		return fmt.Errorf("the redirect to %s is not allowed: no fixed dialer entry in the request context", request.URL)
	}

	ips, err := c.urlValidator.Validate(request.Context(), request.URL.String())
	if err != nil {
		return fmt.Errorf("the redirect to %s is not allowed: %w", request.URL, err)
	}

	fixedEntry.set(request.URL.Hostname(), ips)

	return nil
}

func (c *client) Delete(ctx context.Context, request *Request) (*Response, error) {
	return c.do(ctx, DeleteRequest, request)
}

func (c *client) Get(ctx context.Context, request *Request) (*Response, error) {
	return c.do(ctx, GetRequest, request)
}

func (c *client) Patch(ctx context.Context, request *Request) (*Response, error) {
	return c.do(ctx, PatchRequest, request)
}

func (c *client) Post(ctx context.Context, request *Request) (*Response, error) {
	return c.do(ctx, PostRequest, request)
}

func (c *client) Put(ctx context.Context, request *Request) (*Response, error) {
	return c.do(ctx, PutRequest, request)
}

func (c *client) do(ctx context.Context, method string, request *Request) (*Response, error) {
	ctx, cancel := c.withRequestTimeout(ctx)
	defer cancel()

	req, url, err := request.build()
	logger := c.logger.WithFields(log.Fields{
		"url":    url,
		"method": method,
	})

	if err != nil {
		logger.Error(ctx, "failed to assemble request: %w", err)

		return nil, fmt.Errorf("failed to assemble request: %w", err)
	}

	ctx, err = c.validateUrl(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("url validation failed for %s: %w", url, err)
	}

	c.prepareRequest(ctx, req, request)
	start := c.clock.Now()
	c.writeRequestCounter(ctx, metricClientRequests, metric.Dimensions{
		dimensionMethod: method,
	})
	// Resty increments Attempt without resetting it when a request is reused.
	req.Attempt = 0
	resp, err := req.Execute(method, url)
	totalDuration := c.clock.Now().Sub(start)

	if errors.Is(err, errRetryWaitExceedsContext) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else if resp != nil && resp.RawResponse != nil {
			err = nil
		}
	}

	if errors.Is(err, context.Canceled) {
		c.writeRequestCounter(ctx, metricClientCompletedRequests, metric.Dimensions{
			dimensionMethod:           method,
			dimensionStatusCode:       metric.DimensionDefault,
			dimensionStatusClass:      metric.DimensionDefault,
			metric.DimensionErrorType: errorTypeRequestCanceled,
		})
		c.writeRequestDuration(ctx, method, metric.Dimensions{
			metric.DimensionErrorType: errorTypeRequestCanceled,
		}, float64(totalDuration/time.Millisecond))

		return nil, err
	}

	if err != nil {
		c.writeRequestCounter(ctx, metricClientCompletedRequests, metric.Dimensions{
			dimensionMethod:           method,
			dimensionStatusCode:       metric.DimensionDefault,
			dimensionStatusClass:      metric.DimensionDefault,
			metric.DimensionErrorType: errorTypeRequestFailed,
		})
		c.writeRequestDuration(ctx, method, metric.Dimensions{
			metric.DimensionErrorType: errorTypeRequestFailed,
		}, float64(totalDuration/time.Millisecond))

		return nil, fmt.Errorf("failed to perform %s request to %s: %w", request.restyRequest.Method, request.url.String(), err)
	}

	response := buildResponse(resp, &totalDuration)

	// Only log the duration if we did not get an error.
	// If we get an error, we might not actually have sent anything,
	// so the duration will be very low. If we get back an error (e.g., status 500),
	// we log the duration as this is just a valid http response.
	statusCode := resp.StatusCode()
	responseStatusCode := strconv.Itoa(statusCode)
	statusClass := responseStatusClass(statusCode)
	c.writeRequestCounter(ctx, metricClientCompletedRequests, metric.Dimensions{
		dimensionMethod:           method,
		dimensionStatusCode:       responseStatusCode,
		dimensionStatusClass:      statusClass,
		metric.DimensionErrorType: metric.DimensionDefault,
	})
	requestDurationMs := float64(resp.Time() / time.Millisecond)
	c.writeRequestDuration(ctx, method, metric.Dimensions{
		dimensionStatusCode: responseStatusCode,
	}, requestDurationMs)

	return response, nil
}

func (c *client) withRequestTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if c.requestTimeout <= 0 {
		return ctx, func() {}
	}

	return context.WithTimeout(ctx, c.requestTimeout)
}

func (c *client) validateUrl(ctx context.Context, rawUrl string) (context.Context, error) {
	ips, err := c.urlValidator.Validate(ctx, rawUrl)
	if err != nil {
		return ctx, err
	}

	parsed, err := netUrl.Parse(rawUrl)
	if err != nil {
		return ctx, fmt.Errorf("parsing the url %q: %w", rawUrl, err)
	}

	dialer := &fixedDialerEntry{}
	dialer.set(parsed.Hostname(), ips)

	return withFixedDialerEntry(ctx, dialer), nil
}

func (c *client) prepareRequest(ctx context.Context, req *resty.Request, request *Request) {
	limit := c.responseBodyLimit
	if request.responseBodyLimit != nil {
		limit = *request.responseBodyLimit
	}
	if limit > 0 && request.outputFile == nil {
		ctx = context.WithValue(ctx, responseBodyLimitKey{}, limit)
	}
	req.SetContext(ctx)
	c.setDefaultHeaders(req)
	c.injectTraceId(ctx, req, request)

	if request.outputFile != nil {
		req.SetOutput(*request.outputFile)
	}
}

func (c *client) injectTraceId(ctx context.Context, req *resty.Request, request *Request) {
	if !request.forwardTraceId {
		return
	}

	// do not overwrite the header if it was already provided by the caller
	if _, ok := req.Header[http.CanonicalHeaderKey(xray.TraceIDHeaderKey)]; ok {
		return
	}

	if traceId := tracing.GetTraceIdFromContext(ctx); traceId != nil {
		req.SetHeader(xray.TraceIDHeaderKey, *traceId)
	}
}

func (c *client) setDefaultHeaders(req *resty.Request) {
	for k, v := range c.defaultHeaders {
		// we only set a default header if the request doesn't already carry it, allowing a request to overwrite the defaults
		if _, ok := req.Header[http.CanonicalHeaderKey(k)]; !ok {
			req.SetHeader(k, v)
		}
	}
}

// writeRequestDuration records one request's latency, identified by its method and either the status
// code it answered with or the type of error it failed with.
func (c *client) writeRequestDuration(ctx context.Context, method string, dimensions metric.Dimensions, durationMs float64) {
	dimensions[dimensionMethod] = method

	if _, ok := dimensions[dimensionStatusCode]; !ok {
		dimensions[dimensionStatusCode] = metric.DimensionDefault
	}

	if _, ok := dimensions[metric.DimensionErrorType]; !ok {
		dimensions[metric.DimensionErrorType] = metric.DimensionDefault
	}

	c.metricWriter.WriteOne(ctx, &metric.Datum{
		Priority:   metric.PriorityHigh,
		Timestamp:  time.Now(),
		MetricName: metricRequestDuration,
		Dimensions: dimensions,
		Unit:       metric.UnitMillisecondsAverage,
		Value:      durationMs,
		Kind:       metric.KindHistogram.WithHttpDurationBuckets().Build(),
	})
}

func (c *client) writeRequestCounter(ctx context.Context, metricName string, dimensions metric.Dimensions) {
	c.metricWriter.WriteOne(ctx, &metric.Datum{
		Priority:   metric.PriorityHigh,
		MetricName: metricName,
		Dimensions: dimensions,
		Unit:       metric.UnitCount,
		Value:      1.0,
		Kind:       metric.KindCounter.Build(),
	})
}

func responseStatusClass(statusCode int) string {
	switch {
	case statusCode >= 100 && statusCode <= 199:
		return "1xx"
	case statusCode >= 200 && statusCode <= 299:
		return "2xx"
	case statusCode >= 300 && statusCode <= 399:
		return "3xx"
	case statusCode >= 400 && statusCode <= 499:
		return "4xx"
	case statusCode >= 500 && statusCode <= 599:
		return "5xx"
	default:
		return metric.DimensionDefault
	}
}

func buildResponse(resp *resty.Response, totalDuration *time.Duration) *Response {
	if resp == nil {
		return nil
	}

	body := resp.Body()
	limit := responseBodyLimit(resp.Request.Context())
	truncated := limit > 0 && int64(len(body)) > limit
	if truncated {
		body = body[:limit:limit]
	}

	return &Response{
		Body:            body,
		BodyTruncated:   truncated,
		Cookies:         resp.Cookies(),
		Header:          resp.Header(),
		RequestDuration: resp.Time(),
		StatusCode:      resp.StatusCode(),
		TotalDuration:   totalDuration,
	}
}

func GetClientConfigKey(name string) string {
	return fmt.Sprintf("http_client.%s", name)
}

func UnmarshalClientSettings(config cfg.Config, name string) (Settings, error) {
	var settings Settings
	var err error

	if name == "" {
		name = "default"
	}

	clientsKey := GetClientConfigKey(name)
	defaultClientKey := GetClientConfigKey("default")

	if settings, err = cfg.GetSettings[Settings](config, clientsKey, cfg.UnmarshalWithDefaultsFromKey(defaultClientKey, ".")); err != nil {
		return Settings{}, fmt.Errorf("failed to unmarshal client settings for key '%s': %w", clientsKey, err)
	}

	return settings, nil
}
