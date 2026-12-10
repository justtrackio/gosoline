package consumer

import (
	"context"
	"fmt"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/kafka/admin"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/reslife"
)

const MetadataKeyConsumers = "kafka.consumers"

type ConsumerMetadata struct {
	BootstrapServers []string `json:"bootstrap_servers"`
	GroupId          string   `json:"group_id"`
	Name             string   `json:"name"`
	Topic            string   `json:"topic"`
}

type LifecycleManagerConsumer interface {
	reslife.LifeCycleer
	reslife.Creator
	reslife.Registerer
}

type lifecycleManagerConsumer struct {
	service  *admin.Service
	metadata ConsumerMetadata
}

var _ LifecycleManagerConsumer = &lifecycleManagerConsumer{}

// NewLifecycleManagerConsumer creates a lifecycle factory using the resolved topic name and consumer group ID.
func NewLifecycleManagerConsumer(name, topicName, groupId string, brokers []string) reslife.LifeCycleerFactory {
	return func(ctx context.Context, config cfg.Config, logger log.Logger) (reslife.LifeCycleer, error) {
		service, err := admin.NewService(ctx, logger, brokers)
		if err != nil {
			return nil, fmt.Errorf("could not create kafka admin service: %w", err)
		}

		return &lifecycleManagerConsumer{
			service: service,
			metadata: ConsumerMetadata{
				BootstrapServers: brokers,
				GroupId:          groupId,
				Name:             name,
				Topic:            topicName,
			},
		}, nil
	}
}

func (l *lifecycleManagerConsumer) GetId() string {
	return "kafka/" + l.metadata.Topic + "/consumer/" + l.metadata.GroupId
}

func (l *lifecycleManagerConsumer) Create(ctx context.Context) error {
	return l.service.CreateTopic(ctx, l.metadata.Topic)
}

func (l *lifecycleManagerConsumer) Register(_ context.Context) (key string, metadata any, err error) {
	return MetadataKeyConsumers, l.metadata, nil
}
