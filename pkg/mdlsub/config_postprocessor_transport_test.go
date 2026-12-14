package mdlsub_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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

// Includes an output alias and both shared and dedicated unrelated sources.
const transportSubscriberConfig = `
app:
  env: test
  name: subscriber
  tags: {group: consumer-service}
mdlsub:
  transport: {source_group: catalog}
  shared_kafka_topics: {catalog: entities}
  subscribers:
    client-v0:
      output: transport-profile-store
      source: {tags: {group: catalog}, shared: true, name: client}
      target: {shared: true}
    country:
      output: transport-profile-cleanup
      source: {tags: {group: catalog}, shared: true}
      target: {shared: true}
stream:
  consumer:
    subscriber-mcoins-marketing-catalog-publisher:
      ignore_on_get_model_error: {unknown_version: true}
  input:
    subscriber-mcoins-marketing-catalog-publisher:
      type: transport-profile-test
      max_poll_records: 17
      tags: {group: "{app.tags.group}-{app.name}"}
      topic_id: legacy-override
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

func TestSubscriberTransportConfig(t *testing.T) {
	for _, tc := range []struct {
		name, transport string
		mixed, only     bool
	}{
		{name: "default-mixed", mixed: true},
		{name: "sns-mixed", transport: "sns", mixed: true},
		{name: "sns-only-mixed", transport: "sns", mixed: true, only: true},
		{name: "kafka-pure", transport: "kafka", only: true},
		{name: "kafka-only-mixed", transport: "kafka", mixed: true, only: true},
		{name: "kafka-final-mixed", transport: "kafka", mixed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := subscriberProfileConfig(t, tc.mixed)
			if tc.transport != "" {
				require.NoError(t, config.Option(cfg.WithConfigSetting("mdlsub.transport.input", tc.transport)))
			}
			require.NoError(t, config.Option(cfg.WithConfigSetting("mdlsub.transport.only", tc.only)))
			_, err := cfg.ApplyPostProcessors(config)
			require.NoError(t, err)

			subscribers := make(map[string]*mdlsub.SubscriberSettings)
			require.NoError(t, config.UnmarshalKey(mdlsub.ConfigKeyMdlSubSubscribers, &subscribers))
			expected := 2
			if tc.mixed && !tc.only {
				expected = 4
				assert.Equal(t, "sns", subscribers["credentialPerFeature"].Input)
				assert.Equal(t, "sns", subscribers["firebaseInstanceId"].Input)
			}
			assert.Len(t, subscribers, expected)
			assert.Equal(t, "client", subscribers["client-v0"].SourceModel.Name)
			assert.Equal(t, "transport-profile-store", subscribers["client-v0"].Output)
			assert.Equal(t, "transport-profile-cleanup", subscribers["country"].Output)
			assert.True(t, subscribers["client-v0"].TargetModel.Shared)
			assert.Equal(t, "client-v0", subscribers["client-v0"].TargetModel.Name)

			consumer, err := stream.ReadConsumerSettings(config, transportConsumer)
			require.NoError(t, err)
			if tc.transport == "kafka" {
				assert.Equal(t, "kafka", subscribers["client-v0"].Input)
				input, err := cfg.GetSettings[stream.KafkaInputConfiguration](config, stream.ConfigurableInputKey(transportConsumer))
				require.NoError(t, err)
				assert.Equal(t, kafkaConsumer.ProcessingModeOrdered, input.ProcessingMode)
				assert.Equal(t, kafkaConsumer.FirstOffset, input.StartOffset)
				assert.Equal(t, 17, input.MaxPollRecords)
				assert.Equal(t, "entities", input.TopicId)
				topic, err := kafka.BuildFullTopicName(config, input.ToIdentity(), input.TopicId)
				require.NoError(t, err)
				assert.Equal(t, "catalog-entities", topic)
				group, err := kafka.BuildFullConsumerGroupId(config, input.GroupId)
				require.NoError(t, err)
				assert.Equal(t, "test-consumer-service-subscriber", group)
				assert.True(t, consumer.IgnoreOnGetModelError.UnknownModel)
				assert.True(t, consumer.IgnoreOnGetModelError.UnknownVersion)
				assert.True(t, consumer.Retry.Enabled)
				retry, err := cfg.GetSettings[stream.RetryHandlerSqsSettings](config, stream.ConfigurableConsumerRetryKey(transportConsumer))
				require.NoError(t, err)
				assert.Equal(t, "transport-retry", retry.QueueId)
				assert.Equal(t, 5*time.Minute, retry.After)
				assert.Equal(t, 6, retry.MaxAttempts)
			} else {
				assert.Equal(t, "sns", subscribers["client-v0"].Input)
				assert.False(t, consumer.IgnoreOnGetModelError.UnknownModel)
				assert.True(t, consumer.IgnoreOnGetModelError.UnknownVersion)
				filter, err := config.GetStringSlice(stream.ConfigurableInputKey(transportConsumer) + ".targets[0].filter_policy.modelId")
				require.NoError(t, err)
				assert.ElementsMatch(t, []string{"mcoins.marketing.catalog.client", "mcoins.marketing.catalog.country"}, filter)
			}
		})
	}
}

func TestSubscriberTransportInvalidTransport(t *testing.T) {
	config := subscriberProfileConfig(t, true)
	require.NoError(t, config.Option(cfg.WithConfigSetting("mdlsub.transport.input", "mixed")))
	before, err := config.GetStringMap(mdlsub.ConfigKeyMdlSubSubscribers)
	require.NoError(t, err)
	err = applySubscriberTransport(config)
	require.ErrorContains(t, err, "invalid mdlsub.transport.input")
	after, err := config.GetStringMap(mdlsub.ConfigKeyMdlSubSubscribers)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestSubscriberTransportRunner(t *testing.T) {
	for _, tc := range []struct {
		name, transport string
		mixed, only     bool
		inputs          int
	}{
		{name: "kafka-pure", transport: "kafka", only: true, inputs: 1},
		{name: "kafka-only-mixed", transport: "kafka", mixed: true, only: true, inputs: 1},
		{name: "kafka-final-mixed", transport: "kafka", mixed: true, inputs: 3},
		{name: "default-mixed", mixed: true, inputs: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MDLSUB_TRANSPORT_INPUT", tc.transport)
			if tc.transport == "" {
				require.NoError(t, os.Unsetenv("MDLSUB_TRANSPORT_INPUT"))
			}
			t.Setenv("MDLSUB_TRANSPORT_ONLY", strconv.FormatBool(tc.only))
			t.Setenv("MDLSUB_TRANSPORT_SOURCE_GROUP", "catalog")
			t.Setenv("MDLSUB_TRANSPORT_RETRY_QUEUE_ID", "transport-retry")
			config := subscriberProfileConfig(t, tc.mixed)
			require.NoError(t, config.Option(cfg.WithConfigSetting(stream.ConfigurableConsumerKey(transportConsumer)+".ignore_on_get_model_error.unknown_version", tc.mixed)))
			var inputs []*profileInput
			var constructed []string
			var persisted []int
			outputs := make(map[string]string)
			for _, alias := range []string{"transport-profile-store", "transport-profile-cleanup"} {
				mdlsub.AddOutput(alias, profileOutputFactory(outputs, &persisted))
			}
			factory := profileInputFactory(tc.transport == "kafka", &inputs)
			stream.SetInputFactory("transport-profile-test", factory)
			stream.SetInputFactory(stream.InputTypeKafka, factory)
			t.Cleanup(restoreProfileKafkaInput)
			transformers := make(mdlsub.TransformerMapTypeVersionFactories)
			for _, id := range []string{"catalog.client", "catalog.country", "partner-auth.credentialPerFeature", "terminal-user-events.firebaseInstanceId"} {
				transformers["mcoins.marketing."+id] = mdlsub.TransformerMapVersionFactories{
					0: profileTransformerFactory(tc.only, id, &constructed),
				}
			}
			transformers["mcoins.marketing.catalog.client"][1] = transformers["mcoins.marketing.catalog.client"][0]
			retries := profileRetryServer(t, config)
			overrides := filepath.Join(t.TempDir(), "override.yml")
			require.NoError(t, os.WriteFile(overrides, []byte("mdlsub:\n  subscribers:\n    client-v0:\n      output: transport-profile-cleanup\n      target: {name: client-store-alias}\n"), 0o600))
			exitCode := -1
			options := []application.Option{
				application.WithConfigFile(overrides, "yml"),
				application.WithKernelExitHandler(func(code int) { exitCode = code }),
			}
			options = append(options, application.WithModuleMultiFactory(mdlsub.NewSubscriberFactory(transformers)))
			app, err := application.NewWithInterfaces(appctx.WithContainer(t.Context()), config, log.NewLogger(), options...)
			require.NoError(t, err)
			require.Len(t, inputs, tc.inputs)
			if tc.only {
				assert.ElementsMatch(t, []string{"catalog.client", "catalog.client", "catalog.country"}, constructed)
			} else {
				assert.Len(t, constructed, 5)
			}
			assert.Equal(t, "transport-profile-cleanup", outputs["client-v0"])
			var target mdlsub.SubscriberModel
			require.NoError(t, config.UnmarshalKey("mdlsub.subscribers.client-v0.target", &target))
			assert.Equal(t, "client-store-alias", target.Name)
			app.Run()
			assert.Equal(t, 0, exitCode)
			assertProfileInputs(t, inputs, tc.mixed)
			if tc.transport == "kafka" {
				assert.Equal(t, []int{1, 2, 3}, persisted)
				assertProfileRetries(t, retries, tc.mixed)
			}
		})
	}
}

func assertProfileInputs(t *testing.T, inputs []*profileInput, ignoreVersion bool) {
	t.Helper()
	for _, input := range inputs {
		assert.True(t, input.ran)
		assert.True(t, input.stopped)
		if len(input.messages) > 0 {
			assert.Equal(t, []bool{true, ignoreVersion, false, false, false, false, true, true, true}, input.acks)
		}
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

type profileInput struct {
	messages     []*stream.Message
	acks         []bool
	ran, stopped bool
}

func (i *profileInput) Run(ctx context.Context, process stream.InputProcess) error {
	i.ran = true
	for _, message := range i.messages {
		i.acks = append(i.acks, process(ctx, message))
	}

	return nil
}

func (i *profileInput) Stop(context.Context) { i.stopped = true }
func (*profileInput) IsHealthy() bool        { return true }

func profileMessages() []*stream.Message {
	message := func(model, version, body string) *stream.Message {
		return &stream.Message{Body: body, Attributes: map[string]string{
			"modelId": "mcoins.marketing.catalog." + model,
			"version": version,
			"type":    mdlsub.TypeUpdate,
		}}
	}
	malformed := message("client", "0", `{"id":1}`)
	delete(malformed.Attributes, "type")

	return []*stream.Message{
		message("unsubscribed", "0", "not json"),
		message("client", "99", `{"id":1}`),
		message("client", "0", "not json"),
		malformed,
		message("client", "0", `{"id":500}`),
		message("client", "0", `{"id":501}`),
		message("client", "0", `{"id":1}`),
		message("country", "0", `{"id":2}`),
		message("client", "1", `{"id":3}`),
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

func applySubscriberTransport(config cfg.GosoConf) error {
	_, err := cfg.ApplyPostProcessors(config)

	return err
}

func profileOutputFactory(outputs map[string]string, persisted *[]int) mdlsub.OutputFactory {
	return func(_ context.Context, _ cfg.Config, _ log.Logger, settings *mdlsub.SubscriberSettings, transformers mdlsub.VersionedModelTransformers, name string) (map[int]mdlsub.Output, error) {
		outputs[name] = settings.Output
		result := make(map[int]mdlsub.Output)
		for version := range transformers {
			result[version] = profileOutput{persisted: persisted}
		}

		return result, nil
	}
}

func profileInputFactory(kafka bool, inputs *[]*profileInput) stream.InputFactory {
	return func(_ context.Context, _ cfg.Config, _ log.Logger, name string) (stream.Input, error) {
		input := &profileInput{}
		if name == transportConsumer && kafka {
			input.messages = profileMessages()
		}
		*inputs = append(*inputs, input)

		return input, nil
	}
}

func restoreProfileKafkaInput() {
	stream.SetInputFactory(stream.InputTypeKafka, func(ctx context.Context, config cfg.Config, logger log.Logger, name string) (stream.Input, error) {
		settings, err := cfg.GetSettings[stream.KafkaInputConfiguration](config, stream.ConfigurableInputKey(name))
		if err != nil {
			return nil, err
		}

		return stream.NewKafkaInput(ctx, config, logger, &settings.Settings, name)
	})
}

func profileTransformerFactory(only bool, id string, constructed *[]string) mdlsub.TransformerFactory {
	return func(context.Context, cfg.Config, log.Logger) (mdlsub.ModelTransformer, error) {
		*constructed = append(*constructed, id)
		if only && id != "catalog.client" && id != "catalog.country" {
			return nil, errors.New("unrelated transformer constructed")
		}

		return mdlsub.EraseTransformerTypes[profileModel, profileModel](profileTransformer{}), nil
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

func assertProfileRetries(t *testing.T, requests *[]profileRetryRequest, ignoreVersion bool) {
	t.Helper()
	expected := profileMessages()[1:6]
	if ignoreVersion {
		expected = expected[1:]
	}
	require.Len(t, *requests, len(expected))
	for i, request := range *requests {
		assert.Equal(t, int((5 * time.Minute).Seconds()), request.DelaySeconds)
		var message stream.Message
		require.NoError(t, json.Unmarshal([]byte(request.MessageBody), &message))
		assert.Equal(t, expected[i].Body, message.Body)
		for key, value := range expected[i].Attributes {
			assert.Equal(t, value, message.Attributes[key])
		}
		assert.NotEqual(t, "mcoins.marketing.catalog.unsubscribed", message.Attributes["modelId"])
		assert.Contains(t, message.Attributes, stream.AttributeRetryId)
		assert.Equal(t, "true", message.Attributes["goso.retry.sqs"])
	}
}

func TestSubscriberTransportNoSubscribers(t *testing.T) {
	config := cfg.New(map[string]any{
		"app": map[string]any{"env": "test", "name": "raw-consumer"},
		"mdlsub": map[string]any{
			"transport": map[string]any{"input": "kafka", "source_group": "catalog", "only": true},
		},
	})
	require.NoError(t, applySubscriberTransport(config))
	assert.False(t, config.IsSet("stream.consumer"))
}

func TestSubscriberTransportMissingFactory(t *testing.T) {
	config := subscriberProfileConfig(t, false)
	require.NoError(t, config.Option(cfg.WithConfigSetting("mdlsub.transport.input", "kafka")))
	require.NoError(t, applySubscriberTransport(config))
	factory := mdlsub.NewSubscriberFactory(mdlsub.TransformerMapTypeVersionFactories{})
	_, err := factory(appctx.WithContainer(t.Context()), config, log.NewLogger())
	require.ErrorContains(t, err, "there is no transformer for subscriber")
}

func TestSubscriberTransportPreservesRetrySettings(t *testing.T) {
	config := subscriberProfileConfig(t, false)
	retryKey := stream.ConfigurableConsumerRetryKey(transportConsumer)
	require.NoError(t, config.Option(
		cfg.WithConfigSetting("mdlsub.transport.input", "kafka"),
		cfg.WithConfigSetting("mdlsub.transport.retry_queue_id", "explicit-retry"),
		cfg.WithConfigSetting(retryKey+".after", "2m"),
		cfg.WithConfigSetting(retryKey+".max_attempts", 9),
	))
	require.NoError(t, applySubscriberTransport(config))
	retry, err := cfg.GetSettings[stream.RetryHandlerSqsSettings](config, retryKey)
	require.NoError(t, err)
	assert.Equal(t, "explicit-retry", retry.QueueId)
	assert.Equal(t, 2*time.Minute, retry.After)
	assert.Equal(t, 9, retry.MaxAttempts)
}
