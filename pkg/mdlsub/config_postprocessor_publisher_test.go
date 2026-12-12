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
	for _, shared := range []bool{false, true} {
		for _, modelName := range []string{"app", "network"} {
			t.Run(modelName+map[bool]string{false: "/dedicated", true: "/shared"}[shared], func(t *testing.T) {
				config := cfg.New(map[string]any{
					"app": map[string]any{
						"name":      "subscriber",
						"env":       "test",
						"namespace": "{app.name}",
					},
				})
				modelId := mdl.ModelId{
					Name:          modelName,
					Application:   "management",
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

				topicId := modelName
				if shared {
					topicId = "publisher"
				}
				require.Equal(t, "management-"+topicId, publishedTopic)
				require.Equal(t, publishedTopic, subscribedTopic)
				groupId, err := kafka.BuildFullConsumerGroupId(config, input.GroupId)
				require.NoError(t, err)
				require.Equal(t, "subscriber-subscriber-"+topicId, groupId)
			})
		}
	}
}
