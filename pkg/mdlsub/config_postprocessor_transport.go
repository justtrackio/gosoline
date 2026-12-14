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
	required := make(map[string]any)
	var consumer string
	for name := range subscribers {
		source, err := UnmarshalSubscriberSourceModel(config, name)
		if err != nil {
			return false, err
		}
		if err := source.PadFromConfig(config); err != nil {
			return false, err
		}
		selected := source.Tags["group"] == settings.SourceGroup
		if settings.Only && !selected {
			delete(subscribers, name)
		}
		if !selected || settings.Input != stream.InputTypeKafka {
			continue
		}
		consumer, err = sharedKafkaConsumer(config, name, source, consumer)
		if err != nil {
			return false, err
		}
		required[GetSubscriberConfigKey(name)+".input"] = stream.InputTypeKafka
	}
	if settings.Only {
		// Replace rather than recursively merge so excluded sources stay excluded.
		if err := config.Option(cfg.WithConfigSetting(ConfigKeyMdlSubSubscribers, subscriberConfigReplacement(subscribers))); err != nil {
			return false, err
		}
	}
	if consumer == "" {
		return true, nil
	}

	if err := configureSharedKafkaInput(config, consumer, settings, required); err != nil {
		return false, err
	}

	return true, applyTransportPolicy(config, required)
}

func sharedKafkaConsumer(config cfg.Config, name string, source SubscriberModel, previous string) (string, error) {
	if !source.Shared {
		return "", fmt.Errorf("kafka transport requires %s.source.shared=true; configure overrides on the shared consumer", GetSubscriberConfigKey(name))
	}
	consumer, err := GetSubscriberFQN(config, name, source)
	if err != nil {
		return "", err
	}
	// A profile has one Kafka subscription and one retry queue. Competing
	// readers with different model sets could acknowledge each other's retries.
	if previous != "" && previous != consumer {
		return "", fmt.Errorf("mdlsub.transport requires one shared consumer, got %q and %q", previous, consumer)
	}

	return consumer, nil
}

func configureSharedKafkaInput(config cfg.GosoConf, consumer string, settings subscriberTransportSettings, required map[string]any) error {
	inputKey := stream.ConfigurableInputKey(consumer)
	consumerKey := stream.ConfigurableConsumerKey(consumer)
	required[consumerKey+".input"] = consumer
	required[consumerKey+".ignore_on_get_model_error.unknown_model"] = true

	inputType, err := config.GetString(inputKey+".type", "")
	if err != nil {
		return err
	}
	// Fixture suites replace the generated input on their second pass. Do not
	// create a real SQS reader or let an environment override impersonate a fixture.
	if inputType == stream.InputTypeInMemory {
		if err := applyTransportPolicy(config, map[string]any{inputKey + ".type": stream.InputTypeKafka}); err != nil {
			return err
		}
		required[inputKey+".type"] = stream.InputTypeInMemory
		required[consumerKey+".retry.enabled"] = false

		return nil
	}

	topicID, err := sharedKafkaTopicId(config, settings.SourceGroup)
	if err != nil {
		return err
	}
	required[inputKey+".type"] = stream.InputTypeKafka
	required[inputKey+".tags.group"] = settings.SourceGroup
	required[inputKey+".topic_id"] = topicID
	required[inputKey+".processing_mode"] = string(kafkaConsumer.ProcessingModeOrdered)
	required[inputKey+".start_offset"] = string(kafkaConsumer.FirstOffset)
	required[consumerKey+".retry.enabled"] = true
	required[consumerKey+".retry.type"] = "sqs"
	required[consumerKey+".retry.queue_id"] = settings.RetryQueueID

	return config.Option(
		cfg.WithConfigSetting(consumerKey+".retry.after", "5m", cfg.SkipExisting),
		cfg.WithConfigSetting(consumerKey+".retry.max_attempts", 6, cfg.SkipExisting),
	)
}

// Config reads reapply environment values, even after an explicit write.
func applyTransportPolicy(config cfg.GosoConf, required map[string]any) error {
	for key, want := range required {
		if err := config.Option(cfg.WithConfigSetting(key, want)); err != nil {
			return err
		}
		var got any
		var err error
		if _, ok := want.(bool); ok {
			got, err = config.GetBool(key)
		} else {
			got, err = config.GetString(key)
		}
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("environment override for %s conflicts with mdlsub.transport", key)
		}
	}

	return nil
}

type subscriberConfigReplacement map[string]any

func (s subscriberConfigReplacement) Msi() map[string]any { return s }
