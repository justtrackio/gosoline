package mdlsub

import (
	"testing"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/kafka"
	"github.com/justtrackio/gosoline/pkg/mdl"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/stretchr/testify/require"
)

func TestKafkaPublisherSubscriberTopics(t *testing.T) {
	for _, tc := range []struct {
		group, sharedTopic string
	}{
		{group: "management"},
		{group: "management", sharedTopic: "entities"},
		{group: "catalog", sharedTopic: "publisher"},
	} {
		for _, modelName := range []string{"app", "network"} {
			shared := tc.sharedTopic != ""
			t.Run(tc.group+"/"+modelName+"/"+tc.sharedTopic, func(t *testing.T) {
				config := cfg.New(map[string]any{
					"app": map[string]any{
						"name":      "subscriber",
						"env":       "test",
						"namespace": "{app.name}",
					},
					"mdlsub": map[string]any{
						"shared_kafka_topics": map[string]any{"management": "entities"},
					},
				})
				modelId := mdl.ModelId{
					Name:          modelName,
					Application:   tc.group,
					Tags:          map[string]string{"group": tc.group},
					Env:           "test",
					DomainPattern: "{app.name}",
				}
				output, err := handlePublisherOutputTypeKafka(config, &PublisherSettings{
					ModelId: modelId,
					Shared:  shared,
				}, nil, "")
				require.NoError(t, err)
				publisher := output.(*stream.KafkaOutputConfiguration)
				publishedTopic, err := kafka.BuildFullTopicName(config, publisher.ToIdentity(), publisher.TopicId)
				require.NoError(t, err)

				subscriber := &SubscriberSettings{
					Input: stream.InputTypeKafka,
					SourceModel: SubscriberModel{
						ModelId: modelId,
						Shared:  shared,
					},
				}
				option, err := kafkaSubscriberInputConfigPostProcessor(config, modelName, subscriber, nil)
				require.NoError(t, err)
				require.NoError(t, config.Option(option))
				inputKey, err := getInputConfigKey(config, modelName, subscriber.SourceModel)
				require.NoError(t, err)
				var input stream.KafkaInputConfiguration
				require.NoError(t, config.UnmarshalKey(inputKey, &input))
				subscribedTopic, err := kafka.BuildFullTopicName(config, input.ToIdentity(), input.TopicId)
				require.NoError(t, err)

				topicId, groupSuffix := modelName, modelName
				if shared {
					topicId, groupSuffix = tc.sharedTopic, "publisher"
				}
				require.Equal(t, tc.group+"-"+topicId, publishedTopic)
				require.Equal(t, publishedTopic, subscribedTopic)
				groupId, err := kafka.BuildFullConsumerGroupId(config, input.GroupId)
				require.NoError(t, err)
				require.Equal(t, "subscriber-subscriber-"+groupSuffix, groupId)
			})
		}
	}
}
