package aws_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsCfg "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/justtrackio/gosoline/pkg/cfg"
	gosoAws "github.com/justtrackio/gosoline/pkg/cloud/aws"
	"github.com/justtrackio/gosoline/pkg/cloud/aws/s3"
	"github.com/justtrackio/gosoline/pkg/cloud/aws/ssm"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func isolateAWSConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_REGION", "eu-central-1")

	return dir
}

func TestCredentialsProviderInheritance(t *testing.T) {
	keys := []string{
		"cloud.aws.defaults.credentials_provider",
		"cloud.aws.defaults.clients.default.credentials_provider",
		"cloud.aws.defaults.clients.geoip.credentials_provider",
		"cloud.aws.s3.clients.default.credentials_provider",
		"cloud.aws.s3.clients.geoip.credentials_provider",
	}

	for i, key := range keys {
		t.Run(key, func(t *testing.T) {
			values := map[string]any{}
			for _, lowerKey := range keys[:i] {
				values[lowerKey] = "profile"
			}

			values[key] = "web_identity"
			settings := &gosoAws.ClientSettings{}
			config := cfg.New()
			require.NoError(t, config.Option(cfg.WithConfigMap(values)))
			require.NoError(t, gosoAws.UnmarshalClientSettings(config, settings, "s3", "geoip"))
			assert.Equal(t, "web_identity", settings.CredentialsProvider)
		})
	}

	for _, provider := range []string{"", "default"} {
		t.Run("reset "+provider, func(t *testing.T) {
			settings := &gosoAws.ClientSettings{}
			config := cfg.New()
			require.NoError(
				t,
				config.Option(cfg.WithConfigMap(map[string]any{
					keys[0]: "web_identity",
					keys[4]: provider,
				})),
			)
			require.NoError(t, gosoAws.UnmarshalClientSettings(config, settings, "s3", "geoip"))
			assert.Equal(t, provider, settings.CredentialsProvider)
		})
	}

	settings := &gosoAws.ClientSettings{}
	require.NoError(t, gosoAws.UnmarshalClientSettings(cfg.New(), settings, "s3", ""))
	assert.Equal(t, "default", settings.CredentialsProvider)

	t.Setenv("CLOUD_AWS_S3_CLIENTS_GEOIP_CREDENTIALS_PROVIDER", "profile")
	config := cfg.New()
	require.NoError(t, config.Option(cfg.WithEnvKeyReplacer(cfg.DefaultEnvKeyReplacer)))
	require.NoError(
		t,
		config.Option(cfg.WithConfigMap(map[string]any{keys[0]: "web_identity"})),
	)
	require.NoError(t, gosoAws.UnmarshalClientSettings(config, settings, "s3", "geoip"))
	assert.Equal(t, "profile", settings.CredentialsProvider)
}

func TestCredentialsProviderRequiredInputs(t *testing.T) {
	isolateAWSConfig(t)
	tests := []struct {
		provider string
		role     string
		token    string
		message  string
	}{
		{"unknown", "", "", "unknown credentials_provider"},
		{"assume_role", "", "", "requires assume_role"},
		{"web_identity", "", "", "requires AWS_ROLE_ARN"},
		{"web_identity", " \t", "token", "requires AWS_ROLE_ARN"},
		{"web_identity", "role", "", "requires AWS_WEB_IDENTITY_TOKEN_FILE"},
		{"web_identity", "role", " \t", "requires AWS_WEB_IDENTITY_TOKEN_FILE"},
	}

	for _, test := range tests {
		t.Run(test.provider+" "+test.message, func(t *testing.T) {
			t.Setenv("AWS_ROLE_ARN", test.role)
			t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", test.token)
			settings := gosoAws.ClientSettings{CredentialsProvider: test.provider}
			_, err := gosoAws.GetCredentialsOption(t.Context(), settings)
			require.ErrorContains(t, err, test.message)
			_, err = gosoAws.GetCredentialsProvider(t.Context(), settings)
			require.ErrorContains(t, err, test.message)
		})
	}
}

func TestExplicitProfileRequiresName(t *testing.T) {
	for _, profile := range []string{"", " \t"} {
		t.Run(profile, func(t *testing.T) {
			option, err := gosoAws.GetCredentialsOption(t.Context(), gosoAws.ClientSettings{
				CredentialsProvider: "profile",
				Profile:             profile,
			})
			require.ErrorContains(t, err, "profile is required")
			assert.Nil(t, option)

			provider, err := gosoAws.GetCredentialsProvider(t.Context(), gosoAws.ClientSettings{
				CredentialsProvider: "profile",
				Profile:             profile,
			})
			require.ErrorContains(t, err, "profile is required")
			assert.Nil(t, provider)
		})
	}
}

func TestExplicitProfileIgnoresOtherSettings(t *testing.T) {
	dir := isolateAWSConfig(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "credentials"), []byte("[selected]\naws_access_key_id = profile-key\naws_secret_access_key = profile-secret\n"), 0o600))
	settings := gosoAws.ClientSettings{
		CredentialsProvider: "profile",
		Profile:             "selected",
		AssumeRole:          "ignored",
		Credentials:         gosoAws.Credentials{AccessKeyID: "ignored", SecretAccessKey: "ignored"},
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "ambient-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ambient-secret")
	provider, err := gosoAws.GetCredentialsProvider(t.Context(), settings)
	require.NoError(t, err)
	value, err := provider.Retrieve(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "profile-key", value.AccessKeyID)
	assert.Equal(t, "profile-secret", value.SecretAccessKey)

	option, err := gosoAws.GetCredentialsOption(t.Context(), settings)
	require.NoError(t, err)
	conf, err := awsCfg.LoadDefaultConfig(t.Context(), option)
	require.NoError(t, err)
	value, err = conf.Credentials.Retrieve(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "profile-key", value.AccessKeyID)
}

func TestProfileCredentialsProviderMissingProfile(t *testing.T) {
	isolateAWSConfig(t)
	provider, err := gosoAws.GetCredentialsProvider(t.Context(), gosoAws.ClientSettings{
		CredentialsProvider: "profile",
		Profile:             "missing",
	})
	require.ErrorContains(t, err, `can not load aws config for profile "missing"`)
	assert.Nil(t, provider)
}

func TestExplicitAssumeRoleIgnoresOtherSettings(t *testing.T) {
	isolateAWSConfig(t)
	settings := gosoAws.ClientSettings{
		CredentialsProvider: "assume_role",
		Profile:             "ignored",
		AssumeRole:          "arn:aws:iam::123456789012:role/selected",
		Credentials:         gosoAws.Credentials{AccessKeyID: "ignored"},
	}
	provider, err := gosoAws.GetCredentialsProvider(t.Context(), settings)
	require.NoError(t, err)
	assert.IsType(t, &stscreds.AssumeRoleProvider{}, provider)
	option, err := gosoAws.GetCredentialsOption(t.Context(), settings)
	require.NoError(t, err)
	options := &awsCfg.LoadOptions{}
	require.NoError(t, option(options))
	assert.IsType(t, &stscreds.AssumeRoleProvider{}, options.Credentials)
	assert.Empty(t, options.SharedConfigProfile)
}

func TestDefaultCredentialsProviderPreservesPrecedence(t *testing.T) {
	for _, selection := range []string{"", "default"} {
		t.Run(selection, func(t *testing.T) {
			settings := gosoAws.ClientSettings{
				CredentialsProvider: selection,
				Profile:             "selected",
				AssumeRole:          "ignored",
				Credentials:         gosoAws.Credentials{AccessKeyID: "static"},
			}
			option, err := gosoAws.GetCredentialsOption(t.Context(), settings)
			require.NoError(t, err)
			options := &awsCfg.LoadOptions{}
			require.NoError(t, option(options))
			assert.Equal(t, "selected", options.SharedConfigProfile)
			assert.Nil(t, options.Credentials)
			settings.Profile = ""
			provider, err := gosoAws.GetCredentialsProvider(t.Context(), settings)
			require.NoError(t, err)
			assert.IsType(t, credentials.StaticCredentialsProvider{}, provider)

			empty, err := gosoAws.GetCredentialsProvider(t.Context(), gosoAws.ClientSettings{CredentialsProvider: selection})
			require.NoError(t, err)
			assert.Equal(t, gosoAws.GetDefaultProvider(), empty)
		})
	}
}

func TestCustomLoadOptionsOverrideCredentialsProvider(t *testing.T) {
	dir := isolateAWSConfig(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "credentials"), []byte("[selected]\naws_access_key_id = profile-key\naws_secret_access_key = profile-secret\n"), 0o600))
	t.Setenv("AWS_ROLE_ARN", "arn:aws:iam::123456789012:role/selected")
	t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", filepath.Join(dir, "token"))

	for _, selection := range []string{"", "default", "profile", "assume_role", "web_identity"} {
		t.Run(selection, func(t *testing.T) {
			clientConfig := s3.ClientConfig{
				Settings: s3.ClientSettings{
					ClientSettings: gosoAws.ClientSettings{
						CredentialsProvider: selection,
						Profile:             "selected",
						AssumeRole:          "arn:aws:iam::123456789012:role/selected",
					},
				},
				LoadOptions: []func(*awsCfg.LoadOptions) error{
					awsCfg.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("custom", "custom", "")),
				},
			}
			conf, err := gosoAws.DefaultClientConfig(t.Context(), cfg.New(), log.NewLogger(), clientConfig)
			require.NoError(t, err)
			value, err := conf.Credentials.Retrieve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "custom", value.AccessKeyID)
		})
	}
}

func TestWebIdentityCredentialsRefreshAndNoFallback(t *testing.T) {
	dir := isolateAWSConfig(t)
	tokenPath := filepath.Join(dir, "token")
	require.NoError(t, os.WriteFile(tokenPath, []byte("first-token"), 0o600))
	t.Setenv("AWS_ROLE_ARN", "arn:aws:iam::123456789012:role/selected")
	t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", tokenPath)
	t.Setenv("AWS_ROLE_SESSION_NAME", "test-session")
	t.Setenv("AWS_ACCESS_KEY_ID", "ambient-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ambient-secret")
	t.Setenv("AWS_PROFILE", "ambient")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "credentials"), []byte("[ambient]\naws_access_key_id = profile-key\naws_secret_access_key = profile-secret\n"), 0o600))

	var calls atomic.Int32
	var denied atomic.Bool
	var lifetime atomic.Int64
	lifetime.Store(int64(time.Hour))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "AssumeRoleWithWebIdentity", r.Form.Get("Action"))
		assert.Equal(t, "arn:aws:iam::123456789012:role/selected", r.Form.Get("RoleArn"))
		assert.Equal(t, "test-session", r.Form.Get("RoleSessionName"))
		assert.Empty(t, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "text/xml")

		if denied.Load() {
			w.WriteHeader(http.StatusForbidden)
			_, err := fmt.Fprint(w, `<ErrorResponse><Error><Code>AccessDenied</Code><Message>denied</Message></Error></ErrorResponse>`)
			assert.NoError(t, err)

			return
		}

		_, err := fmt.Fprintf(
			w,
			`<AssumeRoleWithWebIdentityResponse><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>%s</AccessKeyId><SecretAccessKey>secret</SecretAccessKey><SessionToken>session</SessionToken><Expiration>%s</Expiration></Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`,
			[]any{
				r.Form.Get("WebIdentityToken"),
				time.Now().Add(time.Duration(lifetime.Load())).UTC().Format(time.RFC3339),
			}...,
		)
		assert.NoError(t, err)
	}))
	defer server.Close()
	t.Setenv("AWS_ENDPOINT_URL_STS", server.URL)
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", server.URL+"/container")
	t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", server.URL+"/metadata")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "false")

	settings := gosoAws.ClientSettings{
		CredentialsProvider: "web_identity",
		Region:              "eu-central-1",
		Profile:             "ignored",
		AssumeRole:          "ignored",
		Credentials: gosoAws.Credentials{
			AccessKeyID:     "ignored",
			SecretAccessKey: "ignored",
		},
		CredentialsCacheOpts: gosoAws.CredentialsCacheOptions{
			ExpiryWindow:           5 * time.Minute,
			ExpiryWindowJitterFrac: 0,
		},
	}
	clientConfig := s3.ClientConfig{
		Settings: s3.ClientSettings{
			ClientSettings: settings,
		},
	}
	conf, err := gosoAws.DefaultClientConfig(t.Context(), cfg.New(), log.NewLogger(), clientConfig)
	require.NoError(t, err)
	assert.Zero(t, calls.Load(), "construction must not contact STS")
	cache, ok := conf.Credentials.(*aws.CredentialsCache)
	require.True(t, ok)
	value, err := cache.Retrieve(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "first-token", value.AccessKeyID)
	assert.Equal(t, "WebIdentityCredentials", value.Source)
	assert.WithinDuration(t, time.Now().Add(55*time.Minute), value.Expires, 5*time.Second)
	_, err = cache.Retrieve(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 1, calls.Load())

	require.NoError(t, os.WriteFile(tokenPath, []byte("rotated-token"), 0o600))
	cache.Invalidate()
	value, err = cache.Retrieve(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "rotated-token", value.AccessKeyID)
	assert.EqualValues(t, 2, calls.Load())

	lifetime.Store(int64(time.Minute))
	cache.Invalidate()
	value, err = cache.Retrieve(t.Context())
	require.NoError(t, err)
	assert.True(t, value.Expired(), "the expiry window must mark near-expiry credentials for refresh")
	_, err = cache.Retrieve(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 4, calls.Load(), "near-expiry credentials must refresh without invalidation")

	denied.Store(true)
	cache.Invalidate()
	_, err = cache.Retrieve(t.Context())
	require.ErrorContains(t, err, "AccessDenied")
	assert.EqualValues(t, 5, calls.Load())
	require.NoError(t, os.Remove(tokenPath))
	cache.Invalidate()
	_, err = cache.Retrieve(t.Context())
	require.ErrorContains(t, err, "failed to retrieve jwt")
	assert.EqualValues(t, 5, calls.Load())

	config := cfg.New()
	require.NoError(
		t,
		config.Option(cfg.WithConfigMap(map[string]any{
			"cloud.aws.defaults.credentials_provider": "web_identity",
			"cloud.aws.defaults.credentials":          map[string]any{"access_key_id": "ignored"},
		})),
	)
	s3Client, err := s3.NewClient(t.Context(), config, log.NewLogger(), "geoip")
	require.NoError(t, err)
	_, err = s3Client.Options().Credentials.Retrieve(t.Context())
	require.ErrorContains(t, err, "failed to retrieve jwt")
	ssmClient, err := ssm.NewClient(t.Context(), config, log.NewLogger(), "stripe")
	require.NoError(t, err)
	_, err = ssmClient.Options().Credentials.Retrieve(t.Context())
	require.ErrorContains(t, err, "failed to retrieve jwt")
}
