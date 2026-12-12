package mdlsub_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/application"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/kernel"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/mdlsub"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/stretchr/testify/require"
)

const legacyConsumerEncoding stream.EncodingType = "application/x-transport-legacy"

func TestSubscriberTransportLegacyConsumerOverrides(t *testing.T) {
	for _, tc := range []struct {
		name, mode    string
		ignoreVersion bool
	}{
		{name: "strict-version", mode: "both"},
		{name: "ignored-version", mode: "both", ignoreVersion: true},
		{name: "environment-only-overrides", mode: "env", ignoreVersion: true},
		{name: "disjoint-overrides", mode: "split", ignoreVersion: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := legacyConsumerConfig(t)
			configureLegacyConsumerOverrides(t, config, tc.mode, tc.ignoreVersion)
			stream.AddMessageBodyEncoder(legacyConsumerEncoding, transportLegacyEncoder{})
			retries := profileRetryServer(t, config)
			require.NoError(t, applySubscriberTransport(config))
			var inputs []*profileInput
			stream.SetInputFactory(stream.InputTypeKafka, func(context.Context, cfg.Config, log.Logger, string) (stream.Input, error) {
				messages := profileMessages()
				for _, message := range messages {
					message.Body = "legacy:" + message.Body
				}
				input := &profileInput{messages: messages}
				inputs = append(inputs, input)

				return input, nil
			})
			t.Cleanup(restoreProfileKafkaInput)
			var clientWrites, countryWrites []int
			targets := make(map[string]mdlsub.SubscriberModel)
			mdlsub.AddOutput("transport-private-client", profilePrivateOutputFactory(targets, &clientWrites))
			mdlsub.AddOutput("transport-private-country", profilePrivateOutputFactory(targets, &countryWrites))
			transformer := mdlsub.NewGenericTransformer[profileModel, profileModel](profileTransformer{})
			factory := mdlsub.NewSubscriberFactory(mdlsub.TransformerMapTypeVersionFactories{
				"mcoins.marketing.catalog.client":  {0: transformer, 1: transformer},
				"mcoins.marketing.catalog.country": {0: transformer},
			})
			ctx := appctx.WithContainer(t.Context())
			logger := log.NewLogger()
			modules, err := factory(ctx, config, logger)
			require.NoError(t, err)
			require.Len(t, modules, 1)
			consumer, err := modules[transportConsumer](ctx, config, logger)
			require.NoError(t, err)
			require.NoError(t, consumer.Run(ctx))
			require.Equal(t, []int{1, 3}, clientWrites)
			require.Equal(t, []int{2}, countryWrites)
			require.Len(t, inputs, 1)
			assertProfileInputs(t, inputs, tc.ignoreVersion)
			assertLegacyConsumerRetries(t, retries, tc.ignoreVersion)
		})
	}
}

func legacyConsumerConfig(t *testing.T) cfg.GosoConf {
	t.Helper()
	config := cfg.New()
	require.NoError(t, config.Option(
		cfg.WithConfigBytes([]byte(subscriberDefaultConfig), "yml"),
		cfg.WithConfigBytes([]byte(`
app:
  env: test
  name: subscriber
  tags: {group: consumer-service}
mdlsub:
  transport: {input: kafka, source_group: catalog, only: true}
  subscribers:
    client-v0:
      output: transport-private-client
      source: {tags: {group: catalog}, name: client}
      target: {name: client-store}
    country:
      output: transport-private-country
      source: {tags: {group: catalog}}
`), "yml"),
		cfg.WithEnvKeyReplacer(cfg.DefaultEnvKeyReplacer),
	))
	for _, name := range []string{"client-v0", "country"} {
		key := stream.ConfigurableConsumerKey("subscriber-" + name)
		require.NoError(t, config.Option(
			cfg.WithConfigSetting(key+".input", "obsolete-input"),
			cfg.WithConfigSetting(key+".ignore_on_get_model_error.unknown_model", false),
			cfg.WithConfigSetting(key+".retry.enabled", false),
			cfg.WithConfigSetting(key+".retry.type", "obsolete-retry"),
			cfg.WithConfigSetting(key+".retry.queue_id", "obsolete-retry-queue"),
		))
	}

	return config
}

func configureLegacyConsumerOverrides(t *testing.T, config cfg.GosoConf, mode string, ignoreVersion bool) {
	t.Helper()
	for _, name := range []string{"client-v0", "country"} {
		key := stream.ConfigurableConsumerKey("subscriber-" + name)
		if mode != "split" || name == "client-v0" {
			if mode == "env" {
				t.Setenv(strings.ToUpper(cfg.DefaultEnvKeyReplacer.Replace(key+".encoding")), legacyConsumerEncoding.String())
			} else {
				require.NoError(t, config.Option(cfg.WithConfigSetting(key+".encoding", legacyConsumerEncoding)))
			}
		}
		if mode == "env" {
			t.Setenv(strings.ToUpper(cfg.DefaultEnvKeyReplacer.Replace(key+".ignore_on_get_model_error.unknown_version")), strconv.FormatBool(ignoreVersion))
		} else if mode != "split" || name == "country" {
			require.NoError(t, config.Option(cfg.WithConfigSetting(key+".ignore_on_get_model_error.unknown_version", ignoreVersion)))
		}
	}
}

func assertLegacyConsumerRetries(t *testing.T, requests *[]profileRetryRequest, ignoreVersion bool) {
	t.Helper()
	expected := profileMessages()[1:6]
	if ignoreVersion {
		expected = expected[1:]
	}
	require.Len(t, *requests, len(expected))
	for i, request := range *requests {
		var message stream.Message
		require.NoError(t, json.Unmarshal([]byte(request.MessageBody), &message))
		require.Equal(t, "legacy:"+expected[i].Body, message.Body)
		require.Equal(t, expected[i].Attributes["version"], message.Attributes["version"])
		require.Equal(t, "true", message.Attributes["goso.retry.sqs"])
	}
}

func TestSubscriberTransportLegacyConsumerConflicts(t *testing.T) {
	legacyCountry := stream.ConfigurableConsumerKey("subscriber-country")
	shared := stream.ConfigurableConsumerKey(transportConsumer)
	for _, tc := range []struct {
		name, key, field string
		value            any
	}{
		{name: "legacy-version-conflict", key: legacyCountry + ".ignore_on_get_model_error.unknown_version", value: false, field: "ignore_on_get_model_error.unknown_version"},
		{name: "legacy-decoder-conflict", key: legacyCountry + ".encoding", value: stream.EncodingJson, field: "encoding"},
		{name: "shared-version-conflict", key: shared + ".ignore_on_get_model_error.unknown_version", value: false, field: "ignore_on_get_model_error.unknown_version"},
		{name: "shared-decoder-conflict", key: shared + ".encoding", value: stream.EncodingJson, field: "encoding"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := legacyConsumerConfig(t)
			configureLegacyConsumerOverrides(t, config, "both", true)
			require.NoError(t, config.Option(cfg.WithConfigSetting(tc.key, tc.value)))
			constructed := false
			app, err := application.NewWithInterfaces(appctx.WithContainer(t.Context()), config, log.NewLogger(),
				application.WithModuleMultiFactory(func(context.Context, cfg.Config, log.Logger) (map[string]kernel.ModuleFactory, error) {
					constructed = true

					return nil, errors.New("consumer construction must not be reached")
				}),
			)
			require.ErrorContains(t, err, "conflicting consumer setting")
			require.ErrorContains(t, err, tc.field)
			require.Nil(t, app)
			require.False(t, constructed)
		})
	}
}

type transportLegacyEncoder struct{}

func (transportLegacyEncoder) Encode(data any) ([]byte, error) {
	body, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}

	return append([]byte("legacy:"), body...), nil
}

func (transportLegacyEncoder) Decode(data []byte, out any) error {
	body, ok := bytes.CutPrefix(data, []byte("legacy:"))
	if !ok {
		return errors.New("legacy encoding prefix is missing")
	}

	return json.Unmarshal(body, out)
}
