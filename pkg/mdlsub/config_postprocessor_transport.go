package mdlsub

import (
	"fmt"

	"github.com/justtrackio/gosoline/pkg/cfg"
	kafkaConsumer "github.com/justtrackio/gosoline/pkg/kafka/consumer"
	"github.com/justtrackio/gosoline/pkg/stream"
)

func init() {
	cfg.AddPostProcessor(9, "gosoline.mdlsub.transport", subscriberTransportConfigPostProcessor)
}

type subscriberTransportSettings struct {
	Input        string `cfg:"input" default:"sns"`
	SourceGroup  string `cfg:"source_group"`
	Only         bool   `cfg:"only"`
	RetryQueueID string `cfg:"retry_queue_id" default:"transport-retry"`
}

func subscriberTransportConfigPostProcessor(config cfg.GosoConf) (bool, error) {
	settings, err := cfg.GetSettings[subscriberTransportSettings](config, "mdlsub.transport")
	if err != nil {
		return false, err
	}
	if settings.Input != stream.InputTypeSns && settings.Input != stream.InputTypeKafka {
		return false, fmt.Errorf("invalid mdlsub.transport.input %q: expected sns or kafka", settings.Input)
	}
	if settings.Input == stream.InputTypeSns && !settings.Only {
		return false, nil
	}
	if !config.IsSet(ConfigKeyMdlSubSubscribers) {
		return false, nil
	}
	if settings.SourceGroup == "" {
		return false, fmt.Errorf("mdlsub.transport.source_group is required when selecting a transport or source group")
	}

	return configureSubscriberTransport(config, settings)
}

func configureSubscriberTransport(config cfg.GosoConf, settings subscriberTransportSettings) (bool, error) {
	subscribers, err := config.GetStringMap(ConfigKeyMdlSubSubscribers)
	if err != nil {
		return false, err
	}
	retained := make(map[string]any, len(subscribers))
	var options []cfg.Option
	consumers := make(map[string]map[string]any)
	for name, subscriber := range subscribers {
		source, err := UnmarshalSubscriberSourceModel(config, name)
		if err != nil {
			return false, err
		}
		if err := source.PadFromConfig(config); err != nil {
			return false, err
		}
		selected := source.Tags["group"] == settings.SourceGroup
		if settings.Only && !selected {
			continue
		}
		retained[name] = subscriber
		if !selected || settings.Input != stream.InputTypeKafka {
			continue
		}

		inputOptions, err := subscriberKafkaTransportOptions(config, name, source, settings.RetryQueueID, consumers)
		if err != nil {
			return false, err
		}
		options = append(options, inputOptions...)
	}
	for key, overrides := range consumers {
		for field, value := range overrides {
			options = append(options, cfg.WithConfigSetting(key+"."+field, value))
		}
	}

	// Msier goes through cfg's value setter, rather than its recursive map merge.
	options = append([]cfg.Option{
		cfg.WithConfigSetting(ConfigKeyMdlSubSubscribers, subscriberConfigReplacement(retained)),
	}, options...)

	return true, config.Option(options...)
}

func subscriberKafkaTransportOptions(config cfg.Config, name string, source SubscriberModel, retryQueueID string, consumers map[string]map[string]any) ([]cfg.Option, error) {
	previous, err := GetSubscriberFQN(config, name, source)
	if err != nil {
		return nil, err
	}
	source.Shared = true
	consumer, err := GetSubscriberFQN(config, name, source)
	if err != nil {
		return nil, err
	}
	inputKey := stream.ConfigurableInputKey(consumer)
	consumerKey := stream.ConfigurableConsumerKey(consumer)
	if previous != consumer {
		if err := mergeSubscriberConsumerOverrides(config, previous, consumer, consumers); err != nil {
			return nil, err
		}
	}

	options := []cfg.Option{
		cfg.WithConfigSetting(GetSubscriberConfigKey(name)+".input", stream.InputTypeKafka),
		cfg.WithConfigSetting(GetSubscriberConfigKey(name)+".source.shared", true),
		cfg.WithConfigSetting(consumerKey+".ignore_on_get_model_error.unknown_model", true),
	}
	inputType, err := config.GetString(inputKey+".type", "")
	if err != nil {
		return nil, err
	}
	// In-memory fixture inputs must not retain the profile's first-pass SQS retry.
	if inputType == stream.InputTypeInMemory {
		return append(options, cfg.WithConfigSetting(consumerKey+".retry.enabled", false)), nil
	}

	topicId, err := sharedKafkaTopicId(config, source.Tags["group"])
	if err != nil {
		return nil, err
	}

	return append(options,
		cfg.WithConfigSetting(inputKey+".type", stream.InputTypeKafka),
		cfg.WithConfigSetting(inputKey+".tags.group", source.Tags["group"]),
		cfg.WithConfigSetting(inputKey+".topic_id", topicId),
		cfg.WithConfigSetting(inputKey+".processing_mode", kafkaConsumer.ProcessingModeOrdered),
		cfg.WithConfigSetting(inputKey+".start_offset", kafkaConsumer.FirstOffset),
		cfg.WithConfigSetting(consumerKey+".retry.enabled", true),
		cfg.WithConfigSetting(consumerKey+".retry.type", "sqs"),
		cfg.WithConfigSetting(consumerKey+".retry.queue_id", retryQueueID),
		cfg.WithConfigSetting(consumerKey+".retry.after", "5m", cfg.SkipExisting),
		cfg.WithConfigSetting(consumerKey+".retry.max_attempts", 6, cfg.SkipExisting),
	), nil
}

type subscriberConfigReplacement map[string]any

func (s subscriberConfigReplacement) Msi() map[string]any { return s }
