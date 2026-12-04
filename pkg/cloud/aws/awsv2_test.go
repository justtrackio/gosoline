package aws_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/cloud/aws"
	"github.com/justtrackio/gosoline/pkg/exec"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExponentialBackoffDelayer(t *testing.T) {
	initialInterval := time.Millisecond * 100
	maxInerval := time.Minute

	delayer := aws.NewBackoffDelayer(initialInterval, maxInerval)

	i := 1
	last := time.Duration(0)

	for ; i <= 100; i++ {
		delay, err := delayer.BackoffDelay(i, nil)
		assert.NoError(t, err)

		_, err = fmt.Printf("%02d: %s\n", i, delay)
		assert.NoError(t, err)

		assert.True(t, delay > 0)
		assert.True(t, delay <= maxInerval)

		if delay == maxInerval || delay == last {
			break
		}

		last = delay
	}

	assert.True(t, i < 100)
}

func TestUnmarshalDefaultClientSettings(t *testing.T) {
	defaults := aws.ClientSettings{
		Region:              "eu-central-1",
		Endpoint:            "http://localhost:4566",
		CredentialsProvider: "default",
		CredentialsCacheOpts: aws.CredentialsCacheOptions{
			ExpiryWindow:           5 * time.Minute,
			ExpiryWindowJitterFrac: 0.1,
		},
		Backoff: exec.BackoffSettings{
			InitialInterval: 50 * time.Millisecond,
			MaxAttempts:     10,
			MaxElapsedTime:  10 * time.Minute,
			MaxInterval:     10 * time.Second,
		},
	}

	tests := []struct {
		name   string
		values map[string]any
		want   aws.ClientSettings
	}{
		{
			name: "struct defaults",
			want: defaults,
		},
		{
			name: "global defaults",
			values: map[string]any{
				"cloud.aws.defaults.region":                    "us-east-1",
				"cloud.aws.defaults.endpoint":                  "",
				"cloud.aws.defaults.credentials_provider":      "profile",
				"cloud.aws.defaults.profile":                   "shared",
				"cloud.aws.defaults.assume_role":               "role",
				"cloud.aws.defaults.credentials.access_key_id": "key",
				"cloud.aws.defaults.http_client.timeout":       "2s",
				"cloud.aws.defaults.backoff.max_attempts":      3,
			},
			want: func() aws.ClientSettings {
				settings := defaults
				settings.Region = "us-east-1"
				settings.Endpoint = ""
				settings.CredentialsProvider = "profile"
				settings.Profile = "shared"
				settings.AssumeRole = "role"
				settings.Credentials.AccessKeyID = "key"
				settings.HttpClient.Timeout = 2 * time.Second
				settings.Backoff.MaxAttempts = 3

				return settings
			}(),
		},
		{
			name: "default client overrides and inherits global defaults",
			values: map[string]any{
				"cloud.aws.defaults.region":                               "us-east-1",
				"cloud.aws.defaults.profile":                              "shared",
				"cloud.aws.defaults.credentials_provider":                 "profile",
				"cloud.aws.defaults.http_client.timeout":                  "2s",
				"cloud.aws.defaults.backoff.max_attempts":                 3,
				"cloud.aws.defaults.backoff.initial_interval":             "100ms",
				"cloud.aws.defaults.clients.default.region":               "us-west-2",
				"cloud.aws.defaults.clients.default.credentials_provider": "",
				"cloud.aws.defaults.clients.default.http_client.timeout":  "0s",
				"cloud.aws.defaults.clients.default.backoff.max_attempts": 5,
				"cloud.aws.defaults.clients.other.region":                 "ignored",
				"cloud.aws.defaults.clients.other.backoff.max_attempts":   99,
				"cloud.aws.s3.clients.default.region":                     "ignored",
				"cloud.aws.s3.clients.default.backoff.max_attempts":       99,
				"cloud.aws.s3.clients.other.region":                       "ignored",
			},
			want: func() aws.ClientSettings {
				settings := defaults
				settings.Region = "us-west-2"
				settings.Profile = "shared"
				settings.CredentialsProvider = ""
				settings.Backoff.MaxAttempts = 5
				settings.Backoff.InitialInterval = 100 * time.Millisecond

				return settings
			}(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := cfg.New()
			require.NoError(t, config.Option(cfg.WithConfigMap(tt.values)))

			var settings aws.ClientSettings
			require.NoError(t, aws.UnmarshalDefaultClientSettings(config, &settings))
			assert.Equal(t, tt.want, settings)
		})
	}
}

func TestUnmarshalDefaultClientSettingsEnvironment(t *testing.T) {
	t.Setenv("CLOUD_AWS_DEFAULTS_REGION", "us-east-1")
	t.Setenv("CLOUD_AWS_DEFAULTS_ENDPOINT", "")
	t.Setenv("CLOUD_AWS_DEFAULTS_ASSUME_ROLE", "role")
	t.Setenv("CLOUD_AWS_DEFAULTS_PROFILE", "shared")
	t.Setenv("CLOUD_AWS_DEFAULTS_CREDENTIALS_PROVIDER", "profile")

	config := cfg.New()
	require.NoError(t, config.Option(cfg.WithEnvKeyReplacer(cfg.DefaultEnvKeyReplacer)))

	var settings aws.ClientSettings
	require.NoError(t, aws.UnmarshalDefaultClientSettings(config, &settings))
	assert.Equal(t, "us-east-1", settings.Region)
	assert.Empty(t, settings.Endpoint)
	assert.Equal(t, "role", settings.AssumeRole)
	assert.Equal(t, "shared", settings.Profile)
	assert.Equal(t, "profile", settings.CredentialsProvider)

	t.Setenv("CLOUD_AWS_DEFAULTS_CLIENTS_DEFAULT_REGION", "us-west-2")
	require.NoError(t, aws.UnmarshalDefaultClientSettings(config, &settings))
	assert.Equal(t, "us-west-2", settings.Region)
}

func TestUnmarshalDefaultClientSettingsErrors(t *testing.T) {
	keys := []string{
		"cloud.aws.defaults.http_client.timeout",
		"cloud.aws.defaults.clients.default.http_client.timeout",
		"cloud.aws.defaults.backoff.initial_interval",
		"cloud.aws.defaults.clients.default.backoff.initial_interval",
	}

	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			config := cfg.New()
			require.NoError(t, config.Option(cfg.WithConfigMap(map[string]any{key: "invalid"})))

			var settings aws.ClientSettings
			err := aws.UnmarshalDefaultClientSettings(config, &settings)
			require.ErrorContains(t, err, "failed to unmarshal default client settings")
		})
	}
}

func TestUnmarshalClientSettings(t *testing.T) {
	config := cfg.New()

	err := config.Option(cfg.WithConfigMap(map[string]any{
		"cloud.aws": map[string]any{
			"defaults": map[string]any{
				"http_client.timeout": "1s",
				"assume_role":         "role",
				"credentials": map[string]any{
					"access_key_id":     "access key id",
					"secret_access_key": "secret access key",
					"session_token":     "session token",
				},
			},
			"cloudwatch.clients.metrics.http_client": map[string]any{
				"timeout": "2s",
			},
		},
	}))
	assert.NoError(t, err)

	settings := &aws.ClientSettings{}
	err = aws.UnmarshalClientSettings(config, settings, "cloudwatch", "default")
	assert.NoError(t, err)

	assert.Equal(
		t,
		&aws.ClientSettings{
			CredentialsProvider: "default",
			Region:              "eu-central-1",
			Endpoint:            "http://localhost:4566",
			AssumeRole:          "role",
			Credentials: aws.Credentials{
				AccessKeyID:     "access key id",
				SecretAccessKey: "secret access key",
				SessionToken:    "session token",
			},
			CredentialsCacheOpts: aws.CredentialsCacheOptions{
				ExpiryWindow:           5 * time.Minute,
				ExpiryWindowJitterFrac: 0.1,
			},
			HttpClient: aws.ClientHttpSettings{
				Timeout: time.Second,
			},
			Backoff: exec.BackoffSettings{
				CancelDelay:     0,
				InitialInterval: time.Millisecond * 50,
				MaxAttempts:     10,
				MaxElapsedTime:  time.Minute * 10,
				MaxInterval:     time.Second * 10,
			},
		},
		settings,
	)

	settings = &aws.ClientSettings{}
	err = aws.UnmarshalClientSettings(config, settings, "cloudwatch", "metrics")
	assert.NoError(t, err)
	assert.Equal(
		t,
		&aws.ClientSettings{
			CredentialsProvider: "default",
			Region:              "eu-central-1",
			Endpoint:            "http://localhost:4566",
			AssumeRole:          "role",
			Credentials: aws.Credentials{
				AccessKeyID:     "access key id",
				SecretAccessKey: "secret access key",
				SessionToken:    "session token",
			},
			CredentialsCacheOpts: aws.CredentialsCacheOptions{
				ExpiryWindow:           5 * time.Minute,
				ExpiryWindowJitterFrac: 0.1,
			},
			HttpClient: aws.ClientHttpSettings{
				Timeout: time.Second * 2,
			},
			Backoff: exec.BackoffSettings{
				CancelDelay:     0,
				InitialInterval: time.Millisecond * 50,
				MaxAttempts:     10,
				MaxElapsedTime:  time.Minute * 10,
				MaxInterval:     time.Second * 10,
			},
		},
		settings,
	)
}
