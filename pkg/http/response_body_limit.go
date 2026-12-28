package http

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"

	httpHeaders "github.com/go-http-utils/headers"
	"github.com/go-resty/resty/v2"
)

type responseBodyLimitKey struct{}

func responseBodyLimit(ctx context.Context) int64 {
	limit, _ := ctx.Value(responseBodyLimitKey{}).(int64)

	return limit
}

// Resty buffers each attempt before invoking retry conditions. Limit its input,
// not just the final response, without changing how it handles status codes.
type responseBodyTransport struct {
	http.RoundTripper
}

func installResponseBodyLimit(client *resty.Client) *http.Transport {
	base := client.GetClient().Transport
	if wrapped, ok := base.(responseBodyTransport); ok {
		base = wrapped.RoundTripper
	} else {
		client.SetTransport(responseBodyTransport{base})
	}
	transport, _ := base.(*http.Transport)

	return transport
}

func (t responseBodyTransport) CloseIdleConnections() {
	if closer, ok := t.RoundTripper.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (t responseBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.RoundTripper
	if base == nil {
		base = http.DefaultTransport
	}

	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, err
	}

	limit := responseBodyLimit(req.Context())
	if limit == 0 || limit == math.MaxInt64 || resp.Body == http.NoBody {
		return resp, nil
	}

	// net/http decodes implicit gzip. For explicit gzip, decode here so Resty
	// cannot expand an already limited stream into an unbounded allocation.
	body := &limitedResponseBody{Closer: resp.Body}
	var reader io.Reader = resp.Body
	if strings.EqualFold(resp.Header.Get(httpHeaders.ContentEncoding), ContentEncodingGzip) && resp.ContentLength != 0 {
		body.decoder, err = gzip.NewReader(resp.Body)
		if err != nil {
			return nil, errors.Join(err, resp.Body.Close())
		}
		reader = body.decoder
		resp.Header.Del(httpHeaders.ContentEncoding)
		resp.Header.Del(httpHeaders.ContentLength)
		resp.ContentLength = -1
		resp.Uncompressed = true
	}

	// One lookahead byte distinguishes an exact fit from a truncated body.
	body.Reader = io.LimitReader(reader, limit+1)
	resp.Body = body

	return resp, nil
}

type limitedResponseBody struct {
	io.Reader
	io.Closer
	decoder *gzip.Reader
}

func (b *limitedResponseBody) Close() error {
	if b.decoder != nil {
		return errors.Join(b.decoder.Close(), b.Closer.Close())
	}

	return b.Closer.Close()
}
