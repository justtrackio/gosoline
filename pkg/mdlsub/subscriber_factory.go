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
	var subscriberFQN string

	if settings, err = unmarshalSettings(config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal subscriber settings: %w", err)
	}

	if core, err = NewSubscriberCore(ctx, config, logger, settings.Subscribers, transformerFactories); err != nil {
		return nil, fmt.Errorf("failed to create subscriber core: %w", err)
	}

	modules := make(map[string]kernel.ModuleFactory)
	inputs := make(map[string]string)

	for name, subscriberSettings := range settings.Subscribers {
		if subscriberFQN, err = GetSubscriberFQN(config, name, subscriberSettings.SourceModel); err != nil {
			return nil, fmt.Errorf("can not get subscriber fqn for subscriber %s: %w", name, err)
		}

		isNew, err := registerSubscriberInput(inputs, subscriberFQN, subscriberSettings)
		if err != nil {
			return nil, err
		}
		if !isNew {
			continue
		}

		callbackFactory := NewSubscriberCallbackFactory(core, subscriberSettings.SourceModel, subscriberSettings.PersistGraceTime)
		modules[subscriberFQN] = stream.NewUntypedConsumer(subscriberFQN, callbackFactory)
	}

	return modules, nil
}

func registerSubscriberInput(inputs map[string]string, subscriberFQN string, settings *SubscriberSettings) (bool, error) {
	existingInput, exists := inputs[subscriberFQN]
	if !exists {
		inputs[subscriberFQN] = settings.Input

		return true, nil
	}
	if existingInput != settings.Input {
		return false, fmt.Errorf("conflicting input transports for subscriber %q: %q and %q", subscriberFQN, existingInput, settings.Input)
	}

	// Kafka shares the source stream, independently of each model's output identity.
	if settings.SourceModel.Shared && (settings.Input == stream.InputTypeKafka || settings.TargetModel.Shared) {
		return false, nil
	}

	// Reusing a consumer for distinct inputs would subscribe to only part of the data.
	return false, fmt.Errorf("duplicate subscriber name %q for source model %q", subscriberFQN, settings.SourceModel)
}
