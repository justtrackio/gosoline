package mdlsub_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/application"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/kafka"
	kafkaConsumer "github.com/justtrackio/gosoline/pkg/kafka/consumer"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/mdlsub"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const transportConsumer = "subscriber-mcoins-marketing-catalog-publisher"

const transportSubscriberConfig = `
app:
  env: test
  name: subscriber
  tags: {group: consumer-service}
mdlsub:
  subscribers:
    client-v0:
      input: kafka
      output: transport-profile-store
      source: {tags: {group: catalog}, shared: true, name: client}
      target: {name: client-store}
    country:
      input: kafka
      output: transport-profile-cleanup
      source: {tags: {group: catalog}, shared: true}
stream:
  consumer:
    subscriber-mcoins-marketing-catalog-publisher:
      retry: {enabled: true, queue_id: catalog-entity-retry, after: 5m}
  input:
    subscriber-mcoins-marketing-catalog-publisher:
      max_poll_records: 17
      topic_id: entities
    subscriber-mcoins-marketing-partner-auth-publisher:
      type: transport-profile-test
    subscriber-firebaseInstanceId:
      type: transport-profile-test
`

const unrelatedSubscriberConfig = `
mdlsub:
  subscribers:
    credentialPerFeature:
      output: transport-profile-store
      source: {tags: {group: partner-auth}, shared: true}
      target: {shared: true}
    firebaseInstanceId:
      output: transport-profile-store
      source: {tags: {group: terminal-user-events}}
      target: {}
`

func subscriberProfileConfig(t *testing.T, mixed bool) cfg.GosoConf {
	t.Helper()
	config := cfg.New()
	require.NoError(t, config.Option(
		cfg.WithConfigBytes([]byte(subscriberDefaultConfig), "yml"),
		cfg.WithConfigBytes([]byte(transportSubscriberConfig), "yml"),
		cfg.WithEnvKeyReplacer(cfg.DefaultEnvKeyReplacer),
	))
	if mixed {
		require.NoError(t, config.Option(cfg.WithConfigBytes([]byte(unrelatedSubscriberConfig), "yml")))
	}

	return config
}

func TestKafkaSubscriberInputOverrides(t *testing.T) {
	config := subscriberProfileConfig(t, false)
	_, err := cfg.ApplyPostProcessors(config)
	require.NoError(t, err)
	input, err := cfg.GetSettings[stream.KafkaInputConfiguration](config, stream.ConfigurableInputKey(transportConsumer))
	require.NoError(t, err)
	assert.Equal(t, kafkaConsumer.ProcessingModeOrdered, input.ProcessingMode)
	assert.Equal(t, kafkaConsumer.LastOffset, input.StartOffset)
	assert.Equal(t, 17, input.MaxPollRecords)
	topic, err := kafka.BuildFullTopicName(config, input.ToIdentity(), input.TopicId)
	require.NoError(t, err)
	assert.Equal(t, "catalog-entities", topic)
	group, err := kafka.BuildFullConsumerGroupId(config, input.GroupId)
	require.NoError(t, err)
	assert.Equal(t, "test-consumer-service-subscriber", group)

	inputKey := stream.ConfigurableInputKey(transportConsumer)
	t.Setenv(strings.ToUpper(cfg.DefaultEnvKeyReplacer.Replace(inputKey+".topic_id")), "backfill")
	t.Setenv(strings.ToUpper(cfg.DefaultEnvKeyReplacer.Replace(inputKey+".start_offset")), "first")
	config = subscriberProfileConfig(t, false)
	require.NoError(t, config.Option(cfg.WithConfigSetting(inputKey+".processing_mode", "unordered")))
	_, err = cfg.ApplyPostProcessors(config)
	require.NoError(t, err)
	input, err = cfg.GetSettings[stream.KafkaInputConfiguration](config, inputKey)
	require.NoError(t, err)
	assert.Equal(t, "backfill", input.TopicId)
	assert.Equal(t, "publisher", input.GroupId)
	assert.Equal(t, kafkaConsumer.FirstOffset, input.StartOffset)
	assert.Equal(t, kafkaConsumer.ProcessingModeUnordered, input.ProcessingMode)
}

func TestSharedKafkaSubscriberDelivery(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mixed         bool
		ignoreVersion bool
	}{
		{name: "kafka-only"},
		{name: "mixed", mixed: true, ignoreVersion: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := subscriberProfileConfig(t, tc.mixed)
			require.NoError(t, config.Option(
				cfg.WithConfigSetting(stream.ConfigurableInputKey(transportConsumer)+".type", "transport-profile-test"),
				cfg.WithConfigSetting("mdlsub.subscribers.client-v0.output", "transport-profile-client"),
				cfg.WithConfigSetting(stream.ConfigurableConsumerKey(transportConsumer)+".ignore_on_get_model_error.unknown_version", tc.ignoreVersion),
			))
			retries := profileRetryServer(t, config)
			var clients, countries, partners []int
			targets := make(map[string]string)
			mdlsub.AddOutput("transport-profile-client", profileOutputFactory(targets, &clients))
			mdlsub.AddOutput("transport-profile-cleanup", profileOutputFactory(targets, &countries))
			mdlsub.AddOutput("transport-profile-store", profileOutputFactory(targets, &partners))

			records := profileRecords(tc.ignoreVersion)
			input := &profileInput{records: records}
			stream.SetInputFactory("transport-profile-test", func(_ context.Context, _ cfg.Config, _ log.Logger, name string) (stream.Input, error) {
				if name == transportConsumer {
					return input, nil
				}
				if name == "subscriber-mcoins-marketing-partner-auth-publisher" {
					return &profileInput{records: []profileRecord{{partnerModel, "0", mdlsub.TypeUpdate, `{"id":7}`, true}}}, nil
				}

				return &profileInput{}, nil
			})
			transformer := mdlsub.NewGenericTransformer[profileModel, profileModel](profileTransformer{})
			transformers := mdlsub.TransformerMapTypeVersionFactories{
				"mcoins.marketing.catalog.client":                          {0: transformer, 1: transformer},
				"mcoins.marketing.catalog.country":                         {0: transformer},
				partnerModel:                                               {0: transformer},
				"mcoins.marketing.terminal-user-events.firebaseInstanceId": {0: transformer},
			}
			app, err := application.NewWithInterfaces(appctx.WithContainer(t.Context()), config, log.NewLogger(),
				application.WithKernelExitHandler(func(code int) { assert.Zero(t, code) }),
				application.WithModuleMultiFactory(mdlsub.NewSubscriberFactory(transformers)),
			)
			require.NoError(t, err)
			app.Run()
			assert.Equal(t, []int{1, 3}, clients)
			assert.Equal(t, []int{2}, countries)
			assert.Equal(t, "mcoins.marketing.consumer-service.client-store", targets["client-v0"])
			assert.Equal(t, "mcoins.marketing.consumer-service.country", targets["country"])
			if !tc.mixed {
				assert.Empty(t, partners)
				assert.NotContains(t, targets, "firebaseInstanceId")
			} else {
				assert.Equal(t, []int{7}, partners)
				assert.Contains(t, targets, "firebaseInstanceId")
			}
			assertProfileRetries(t, records, input.acks, *retries)
		})
	}
}

type profileModel struct {
	ID int `json:"id"`
}

func (m profileModel) GetId() any { return m.ID }

type profileTransformer struct{}

func (profileTransformer) Transform(_ context.Context, input profileModel) (*profileModel, error) {
	if input.ID == 500 {
		return nil, errors.New("transform failed")
	}

	return &input, nil
}

type profileOutput struct{ persisted *[]int }

func (o profileOutput) Persist(_ context.Context, model mdlsub.Model, _ string) error {
	id := model.GetId().(int)
	if id == 501 {
		return errors.New("persist failed")
	}
	*o.persisted = append(*o.persisted, id)

	return nil
}

type profileRecord struct {
	model, version, event, body string
	ack                         bool
}

type profileInput struct {
	records []profileRecord
	acks    []bool
}

func (i *profileInput) Run(ctx context.Context, process stream.InputProcess) error {
	for _, record := range i.records {
		attributes := map[string]string{"version": record.version}
		if record.model != "" {
			attributes["modelId"] = record.model
		}
		if record.event != "" {
			attributes["type"] = record.event
		}
		ack := process(ctx, &stream.Message{
			Body:       []byte(record.body),
			Attributes: attributes,
		})
		i.acks = append(i.acks, ack)
	}

	return nil
}

func (*profileInput) Stop(context.Context) {}
func (*profileInput) IsHealthy() bool      { return true }

const partnerModel = "mcoins.marketing.partner-auth.credentialPerFeature"

func profileRecords(ignoreVersion bool) []profileRecord {
	const (
		client  = "mcoins.marketing.catalog.client"
		country = "mcoins.marketing.catalog.country"
		other   = "mcoins.marketing.catalog.unsubscribed"
		update  = mdlsub.TypeUpdate
	)

	return []profileRecord{
		{other, "0", update, "not json", true},
		{other, "0", "", `{"id":4}`, true},
		{other, "bad", update, `{"id":5}`, true},
		{partnerModel, "0", update, `{"id":6}`, true},
		{"", "0", update, `{"id":8}`, false},
		{client, "bad", update, `{"id":9}`, false},
		{client, "0", "", `{"id":10}`, false},
		{client, "99", update, `{"id":11}`, ignoreVersion},
		{client, "0", update, "not json", false},
		{client, "0", update, `{"id":500}`, false},
		{client, "0", update, `{"id":501}`, false},
		{client, "0", update, `{"id":1}`, true},
		{country, "0", update, `{"id":2}`, true},
		{client, "1", update, `{"id":3}`, true},
	}
}

const subscriberDefaultConfig = `app:
  namespace: "{app.env}.{app.tags.group}"
  model_id:
    domain_pattern: "{app.tags.project}.{app.tags.family}.{app.tags.group}"
  tags: {project: mcoins, family: marketing}
kafka:
  naming:
    group_pattern: "{app.namespace}-{app.name}"
    topic_pattern: "{app.tags.group}-{topicId}"
cloud:
  aws:
    sqs:
      clients:
        default:
          naming:
            queue_pattern: "{app.namespace}-{app.name}-{queueId}"
`

func profileOutputFactory(targets map[string]string, persisted *[]int) mdlsub.OutputFactory {
	return func(_ context.Context, config cfg.Config, _ log.Logger, settings *mdlsub.SubscriberSettings, transformers mdlsub.VersionedModelTransformers, name string) (map[int]mdlsub.Output, error) {
		if targets != nil {
			target := settings.TargetModel
			if err := target.PadFromConfig(config); err != nil {
				return nil, err
			}
			targets[name] = target.String()
		}
		result := make(map[int]mdlsub.Output, len(transformers))
		for version := range transformers {
			result[version] = profileOutput{persisted: persisted}
		}

		return result, nil
	}
}

type profileRetryRequest struct {
	DelaySeconds int
	MessageBody  string
}

func profileRetryServer(t *testing.T, config cfg.GosoConf) *[]profileRetryRequest {
	t.Helper()
	var requests []profileRetryRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		if strings.HasSuffix(r.Header.Get("X-Amz-Target"), ".ReceiveMessage") {
			_, err := w.Write([]byte(`{}`))
			assert.NoError(t, err)

			return
		}
		assert.True(t, strings.HasSuffix(r.Header.Get("X-Amz-Target"), ".SendMessage"))
		var request profileRetryRequest
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		requests = append(requests, request)
		_, err := w.Write([]byte(`{"MessageId":"test"}`))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	require.NoError(t, config.Option(cfg.WithConfigSetting("cloud.aws.sqs.clients.default.endpoint", server.URL)))

	return &requests
}

func assertProfileRetries(t *testing.T, records []profileRecord, acks []bool, requests []profileRetryRequest) {
	t.Helper()
	require.Len(t, acks, len(records))
	for i, record := range records {
		assert.Equal(t, record.ack, acks[i], "ack for %+v", record)
		if record.ack {
			continue
		}
		require.NotEmpty(t, requests, "missing retry for %+v", record)
		request := requests[0]
		requests = requests[1:]
		assert.Equal(t, 300, request.DelaySeconds)
		var message stream.Message
		require.NoError(t, json.Unmarshal([]byte(request.MessageBody), &message))
		assert.Equal(t, []byte(record.body), message.Body)
		assert.Equal(t, record.model, message.Attributes["modelId"])
		assert.Equal(t, record.version, message.Attributes["version"])
		assert.Equal(t, record.event, message.Attributes["type"])
		assert.Contains(t, message.Attributes, stream.AttributeRetryId)
		assert.Equal(t, "true", message.Attributes["goso.retry.sqs"])
	}
	assert.Empty(t, requests)
}

func TestSharedKafkaSubscriberStrictMode(t *testing.T) {
	config := subscriberProfileConfig(t, true)
	require.NoError(t, config.Option(
		cfg.WithConfigSetting(stream.ConfigurableConsumerKey(transportConsumer)+".ignore_on_get_model_error.unknown_model", false),
	))
	_, err := cfg.ApplyPostProcessors(config)
	require.NoError(t, err)
	for _, name := range []string{transportConsumer, "subscriber-mcoins-marketing-partner-auth-publisher"} {
		settings, err := stream.ReadConsumerSettings(config, name)
		require.NoError(t, err)
		assert.False(t, settings.IgnoreOnGetModelError.UnknownModel, name)
	}
}

func TestSubscriberTransportMissingFactory(t *testing.T) {
	config := subscriberProfileConfig(t, false)
	_, err := cfg.ApplyPostProcessors(config)
	require.NoError(t, err)
	factory := mdlsub.NewSubscriberFactory(mdlsub.TransformerMapTypeVersionFactories{})
	_, err = factory(appctx.WithContainer(t.Context()), config, log.NewLogger())
	require.ErrorContains(t, err, "there is no transformer for subscriber")
}
