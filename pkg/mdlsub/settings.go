package mdlsub

import (
	"fmt"
	"time"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/mdl"
)

const (
	ConfigKeyMdlSub            = "mdlsub"
	ConfigKeyMdlSubSubscribers = "mdlsub.subscribers"

	sharedName = "publisher"
)

func kafkaTopicId(config cfg.Config, model *mdl.ModelId, shared bool) (string, error) {
	if !shared {
		return model.Name, nil
	}

	return sharedKafkaTopicId(config, model.Tags["group"])
}

// A source group can override the shared topic without renaming its consumer group.
func sharedKafkaTopicId(config cfg.Config, group string) (string, error) {
	if group == "" {
		return sharedName, nil
	}

	return config.GetString("mdlsub.shared_kafka_topics."+group, sharedName)
}

type Settings struct {
	Subscribers map[string]*SubscriberSettings `cfg:"subscribers"`
}

type SubscriberSettings struct {
	Input            string          `cfg:"input" default:"sns"`
	Output           string          `cfg:"output"`
	PersistGraceTime time.Duration   `cfg:"persist_grace_time" default:"10s" validate:"min=0"`
	RunnerCount      int             `cfg:"runner_count" default:"10" validate:"min=1"`
	SourceModel      SubscriberModel `cfg:"source"`
	TargetModel      SubscriberModel `cfg:"target"`
}

func unmarshalSettings(config cfg.Config) (*Settings, error) {
	settings := &Settings{
		Subscribers: make(map[string]*SubscriberSettings),
	}
	if err := config.UnmarshalKey(fmt.Sprintf("%s.%s", ConfigKeyMdlSub, "subscribers"), &settings.Subscribers); err != nil {
		return nil, fmt.Errorf("failed to unmarshal mdlsub subscribers settings: %w", err)
	}

	for name, subscriberSettings := range settings.Subscribers {
		if subscriberSettings.SourceModel.Name == "" {
			subscriberSettings.SourceModel.Name = name
		}

		if subscriberSettings.TargetModel.Name == "" {
			subscriberSettings.TargetModel.Name = name
		}
	}

	return settings, nil
}
