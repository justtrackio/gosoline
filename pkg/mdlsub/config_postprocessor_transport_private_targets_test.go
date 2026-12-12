package mdlsub_test

import (
	"context"
	"testing"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/mdlsub"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/stretchr/testify/require"
)

func TestSubscriberTransportPrivateTargets(t *testing.T) {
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
	))
	retries := profileRetryServer(t, config)
	require.NoError(t, applySubscriberTransport(config))
	var inputs []*profileInput
	stream.SetInputFactory(stream.InputTypeKafka, profileInputFactory(true, &inputs))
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
	require.Contains(t, modules, transportConsumer)
	consumer, err := modules[transportConsumer](ctx, config, logger)
	require.NoError(t, err)
	require.NoError(t, consumer.Run(ctx))

	require.Equal(t, []int{1, 3}, clientWrites)
	require.Equal(t, []int{2}, countryWrites)
	require.False(t, targets["client-v0"].Shared)
	require.False(t, targets["country"].Shared)
	require.Equal(t, "mcoins.marketing.consumer-service.client-store", targets["client-v0"].String())
	require.Equal(t, "mcoins.marketing.consumer-service.country", targets["country"].String())
	require.Len(t, inputs, 1)
	assertProfileInputs(t, inputs, false)
	assertProfileRetries(t, retries, false)
}

func profilePrivateOutputFactory(targets map[string]mdlsub.SubscriberModel, persisted *[]int) mdlsub.OutputFactory {
	return func(_ context.Context, config cfg.Config, _ log.Logger, settings *mdlsub.SubscriberSettings, transformers mdlsub.VersionedModelTransformers, name string) (map[int]mdlsub.Output, error) {
		target := settings.TargetModel
		if err := target.PadFromConfig(config); err != nil {
			return nil, err
		}
		targets[name] = target
		outputs := make(map[int]mdlsub.Output, len(transformers))
		for version := range transformers {
			outputs[version] = profileOutput{persisted: persisted}
		}

		return outputs, nil
	}
}

func TestSubscriberFactoryRejectsConflictingSharedTransports(t *testing.T) {
	for _, tc := range []struct {
		name, clientInput, countryInput string
	}{
		{name: "client-sns-country-kafka", clientInput: stream.InputTypeSns, countryInput: stream.InputTypeKafka},
		{name: "client-kafka-country-sns", clientInput: stream.InputTypeKafka, countryInput: stream.InputTypeSns},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := subscriberProfileConfig(t, false)
			require.NoError(t, config.Option(
				cfg.WithConfigSetting("mdlsub.subscribers.client-v0.input", tc.clientInput),
				cfg.WithConfigSetting("mdlsub.subscribers.country.input", tc.countryInput),
				cfg.WithConfigSetting("mdlsub.subscribers.client-v0.target.shared", false),
				cfg.WithConfigSetting("mdlsub.subscribers.country.target.shared", false),
			))
			require.NoError(t, applySubscriberTransport(config))
			var writes []int
			outputs := make(map[string]string)
			for _, alias := range []string{"transport-profile-store", "transport-profile-cleanup"} {
				mdlsub.AddOutput(alias, profileOutputFactory(outputs, &writes))
			}
			transformer := mdlsub.NewGenericTransformer[profileModel, profileModel](profileTransformer{})
			factory := mdlsub.NewSubscriberFactory(mdlsub.TransformerMapTypeVersionFactories{
				"mcoins.marketing.catalog.client":  {0: transformer},
				"mcoins.marketing.catalog.country": {0: transformer},
			})
			modules, err := factory(appctx.WithContainer(t.Context()), config, log.NewLogger())
			require.ErrorContains(t, err, "conflicting input transports")
			require.ErrorContains(t, err, stream.InputTypeSns)
			require.ErrorContains(t, err, stream.InputTypeKafka)
			require.Nil(t, modules)
			require.Empty(t, writes)
		})
	}
}
