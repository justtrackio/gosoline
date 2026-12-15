package mdlsub

import (
	"testing"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/kafka"
	kafkaConsumer "github.com/justtrackio/gosoline/pkg/kafka/consumer"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/stretchr/testify/require"
)

func TestKafkaPublisherSubscriberTopics(t *testing.T) {
	for _, tc := range []struct {
		name, override, topic, group string
		shared                       bool
	}{
		{name: "dedicated", topic: "app", group: "app"},
		{name: "shared", shared: true, topic: "publisher", group: "publisher"},
		{name: "override", shared: true, override: "entities", topic: "entities", group: "publisher"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := cfg.New()
			require.NoError(t, config.Option(
				cfg.WithConfigBytes([]byte(`
app:
  name: subscriber
  env: test
  namespace: "{app.name}"
  model_id: {domain_pattern: "{app.tags.group}"}
  tags: {group: management}
kafka:
  naming: {topic_pattern: "{app.tags.group}-{topicId}"}
mdlsub:
  publishers:
    app: {output_type: kafka}
  subscribers:
    app: {input: kafka, source: {tags: {group: management}}}
`), "yml"),
				cfg.WithConfigSetting("mdlsub.publishers.app.shared", tc.shared),
				cfg.WithConfigSetting("mdlsub.subscribers.app.source.shared", tc.shared),
			))
			consumerName := "subscriber-app"
			if tc.shared {
				consumerName = "subscriber-management-publisher"
			}
			inputKey := stream.ConfigurableInputKey(consumerName)
			const outputKey = "stream.output.publisher-app"
			if tc.override != "" {
				require.NoError(t, config.Option(
					cfg.WithConfigSetting(inputKey+".topic_id", tc.override),
					cfg.WithConfigSetting(outputKey+".topic_id", tc.override),
				))
			}

			_, err := PublisherConfigPostProcessor(config)
			require.NoError(t, err)
			_, err = SubscriberConfigPostProcessor(config)
			require.NoError(t, err)
			output, err := cfg.GetSettings[stream.KafkaOutputConfiguration](config, outputKey)
			require.NoError(t, err)
			input, err := cfg.GetSettings[stream.KafkaInputConfiguration](config, inputKey)
			require.NoError(t, err)
			require.Equal(t, kafkaConsumer.ProcessingModeOrdered, input.ProcessingMode)
			consumer, err := stream.ReadConsumerSettings(config, consumerName)
			require.NoError(t, err)
			require.Equal(t, tc.shared, consumer.IgnoreOnGetModelError.UnknownModel)
			published, err := kafka.BuildFullTopicName(config, output.ToIdentity(), output.TopicId)
			require.NoError(t, err)
			subscribed, err := kafka.BuildFullTopicName(config, input.ToIdentity(), input.TopicId)
			require.NoError(t, err)
			require.Equal(t, "management-"+tc.topic, published)
			require.Equal(t, published, subscribed)
			group, err := kafka.BuildFullConsumerGroupId(config, input.GroupId)
			require.NoError(t, err)
			require.Equal(t, "subscriber-subscriber-"+tc.group, group)
		})
	}
}
