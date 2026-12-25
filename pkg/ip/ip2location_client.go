package ip

import (
	"context"
	"encoding/json"
	"fmt"
	goHttp "net/http"
	"strings"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/http"
	"github.com/justtrackio/gosoline/pkg/log"
)

const (
	ip2LocationUrl       = "https://api.ip2location.io/"
	ip2LocationConfigKey = configKey + ".ip2location"
)

type Ip2LocationConfig struct {
	ApiKey string `cfg:"api_key" json:"api_key" default:""`
}

type Ip2LocationClient struct {
	logger log.Logger
	http   http.Client
	url    string
	apiKey string
}

type Ip2LocationError struct {
	ErrorCode    int    `json:"error_code"`
	ErrorMessage string `json:"error_message"`
}

type Ip2LocationData struct {
	Ip          string            `json:"ip"`
	CountryCode string            `json:"country_code"`
	CountryName string            `json:"country_name"`
	RegionName  string            `json:"region_name"`
	CityName    string            `json:"city_name"`
	Latitude    float64           `json:"latitude"`
	Longitude   float64           `json:"longitude"`
	ZipCode     string            `json:"zip_code"`
	TimeZone    string            `json:"time_zone"`
	Asn         string            `json:"asn"`
	As          string            `json:"as"`
	IsProxy     bool              `json:"is_proxy"`
	Error       *Ip2LocationError `json:"error,omitempty"`
}

func (d *Ip2LocationData) toIpData() *Data {
	org := d.As
	if d.Asn != "" && d.As != "" {
		org = fmt.Sprintf("AS%s %s", d.Asn, d.As)
	} else if d.Asn != "" {
		org = fmt.Sprintf("AS%s", d.Asn)
	}

	return &Data{
		Ip:       d.Ip,
		Hostname: "",
		City:     d.CityName,
		Region:   d.RegionName,
		Country:  d.CountryCode,
		Loc:      fmt.Sprintf("%.6f,%.6f", d.Latitude, d.Longitude),
		Org:      org,
		Postal:   d.ZipCode,
		Timezone: d.TimeZone,
		Readme:   "",
	}
}

type ip2LocationClientCtxKey string

func ProvideIp2LocationClient(ctx context.Context, config cfg.Config, logger log.Logger) (Client, error) {
	return appctx.Provide(ctx, ip2LocationClientCtxKey("default"), func() (Client, error) {
		return NewIp2LocationClient(ctx, config, logger)
	})
}

func NewIp2LocationClient(ctx context.Context, config cfg.Config, logger log.Logger) (Client, error) {
	httpClient, err := http.ProvideHttpClient(ctx, config, logger, "ip2Location")
	if err != nil {
		return nil, fmt.Errorf("can not create http client: %w", err)
	}

	settings, err := cfg.GetSettings[Ip2LocationConfig](config, ip2LocationConfigKey)
	if err != nil {
		return nil, fmt.Errorf("could not unmarshal ip2location config: %w", err)
	}

	return &Ip2LocationClient{
		logger: logger,
		http:   httpClient,
		url:    ip2LocationUrl,
		apiKey: strings.TrimSpace(settings.ApiKey),
	}, nil
}

func (c *Ip2LocationClient) GetIpData(ctx context.Context) (*Data, error) {
	req := c.http.NewRequest().
		WithUrl(c.url).
		WithHeader("Accept", http.MimeTypeApplicationJson)

	if c.apiKey != "" {
		req.WithHeader("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.http.Get(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("could not request ip2location api: %w", err)
	}

	if resp.StatusCode != goHttp.StatusOK {
		return nil, fmt.Errorf("received non-ok status from ip2location api: %d", resp.StatusCode)
	}

	if len(resp.Body) == 0 {
		return nil, fmt.Errorf("ip2location response body is empty")
	}

	var data Ip2LocationData
	if err := json.Unmarshal(resp.Body, &data); err != nil {
		return nil, fmt.Errorf("error unmarshalling ip data from ip2location response: %w", err)
	}

	if data.Error != nil {
		return nil, fmt.Errorf("ip2location api error %d: %s", data.Error.ErrorCode, data.Error.ErrorMessage)
	}

	return data.toIpData(), nil
}
