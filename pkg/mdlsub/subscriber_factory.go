package mdlsub

import (
	"context"
	"fmt"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/kernel"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/stream"
)

func NewSubscriberFactory(transformerFactoryMap TransformerMapTypeVersionFactories) kernel.ModuleMultiFactory {
	return func(ctx context.Context, config cfg.Config, logger log.Logger) (map[string]kernel.ModuleFactory, error) {
		return SubscriberFactory(ctx, config, logger, transformerFactoryMap)
	}
}

func SubscriberFactory(ctx context.Context, config cfg.Config, logger log.Logger, transformerFactories TransformerMapTypeVersionFactories) (map[string]kernel.ModuleFactory, error) {
	var err error
	var core SubscriberCore
	var settings *Settings

	if settings, err = unmarshalSettings(config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal subscriber settings: %w", err)
	}

	if core, err = NewSubscriberCore(ctx, config, logger, settings.Subscribers, transformerFactories); err != nil {
		return nil, fmt.Errorf("failed to create subscriber core: %w", err)
	}

	inputs := make(map[string]*SubscriberSettings)
	// Explicit shared Kafka inputs may compete for partitions of the same
	// topic. Keep their common routing, but never dispatch to an SNS model.
	var kafkaModels map[string]bool
	for name, subscriber := range settings.Subscribers {
		fqn, err := GetSubscriberFQN(config, name, subscriber.SourceModel)
		if err != nil {
			return nil, fmt.Errorf("can not get subscriber fqn for subscriber %s: %w", name, err)
		}

		input, exists := inputs[fqn]
		if !exists {
			inputs[fqn] = subscriber
		} else if err := checkSharedInput(fqn, input, subscriber); err != nil {
			return nil, err
		}
		if subscriber.SourceModel.Shared && subscriber.Input == stream.InputTypeKafka {
			if kafkaModels == nil {
				kafkaModels = make(map[string]bool)
			}
			kafkaModels[subscriber.SourceModel.String()] = true
		}
	}

	modules := make(map[string]kernel.ModuleFactory, len(inputs))
	for fqn, input := range inputs {
		var models map[string]bool
		if input.SourceModel.Shared && input.Input == stream.InputTypeKafka {
			models = kafkaModels
		}
		callbackFactory := newSubscriberCallbackFactory(core, input.SourceModel, input.PersistGraceTime, models)
		modules[fqn] = stream.NewUntypedConsumer(fqn, callbackFactory)
	}

	return modules, nil
}

func checkSharedInput(fqn string, first, next *SubscriberSettings) error {
	if first.Input != next.Input {
		return fmt.Errorf("conflicting input transports for subscriber %q: %q and %q", fqn, first.Input, next.Input)
	}

	// Kafka shares the source stream independently of each model's output identity.
	if !first.SourceModel.Shared || !next.SourceModel.Shared ||
		(first.Input != stream.InputTypeKafka && (!first.TargetModel.Shared || !next.TargetModel.Shared)) {
		return fmt.Errorf("duplicate subscriber name %q for source model %q", fqn, next.SourceModel)
	}
	if first.Input == stream.InputTypeKafka && first.PersistGraceTime != next.PersistGraceTime {
		return fmt.Errorf("conflicting persist_grace_time for subscriber %q: %s and %s", fqn, first.PersistGraceTime, next.PersistGraceTime)
	}

	return nil
}
