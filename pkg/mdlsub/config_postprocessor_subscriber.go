package mdlsub

import (
	"fmt"
	"slices"
	"strings"

	"github.com/justtrackio/gosoline/pkg/cfg"
	kafkaConsumer "github.com/justtrackio/gosoline/pkg/kafka/consumer"
	"github.com/justtrackio/gosoline/pkg/kvstore"
	"github.com/justtrackio/gosoline/pkg/stream"
)

func init() {
	cfg.AddPostProcessor(8, "gosoline.mdlsub.subscriber", SubscriberConfigPostProcessor)
}

type (
	SubscriberInputConfigPostProcessor  func(config cfg.GosoConf, name string, subscriberSettings *SubscriberSettings, modelIds []string) (cfg.Option, error)
	SubscriberOutputConfigPostProcessor func(config cfg.GosoConf, name string, subscriberSettings *SubscriberSettings) (cfg.Option, error)
)

var subscriberInputConfigPostProcessors = map[string]SubscriberInputConfigPostProcessor{
	stream.InputTypeKafka:   kafkaSubscriberInputConfigPostProcessor,
	stream.InputTypeKinesis: kinesisSubscriberInputConfigPostProcessor,
	stream.InputTypeSns:     snsSubscriberInputConfigPostProcessor,
}

var subscriberOutputConfigPostProcessors = map[string]SubscriberOutputConfigPostProcessor{
	OutputTypeKvstore: kvstoreSubscriberOutputConfigPostProcessor,
}

func SubscriberConfigPostProcessor(config cfg.GosoConf) (bool, error) {
	if !config.IsSet(ConfigKeyMdlSubSubscribers) {
		return false, nil
	}

	settings, err := unmarshalSettings(config)
	if err != nil {
		return false, fmt.Errorf("failed to unmarshal mdlsub settings: %w", err)
	}

	// Collect all modelIds per input key so we can build filter policies
	modelIdsByInput, err := collectModelIdsByInput(config, settings)
	if err != nil {
		return false, err
	}

	for name, subscriberSettings := range settings.Subscribers {
		inputKey, err := getInputKeyForSubscriber(config, name, subscriberSettings)
		if err != nil {
			return false, err
		}

		modelIds := modelIdsByInput[inputKey]

		if err := processSubscriberConfig(config, name, subscriberSettings, modelIds); err != nil {
			return false, err
		}
	}

	return true, nil
}

func collectModelIdsByInput(config cfg.Config, settings *Settings) (map[string][]string, error) {
	result := make(map[string][]string)

	for name, subscriberSettings := range settings.Subscribers {
		if subscriberSettings.Input != stream.InputTypeSns {
			continue
		}

		inputKey, err := getInputKeyForSubscriber(config, name, subscriberSettings)
		if err != nil {
			return nil, err
		}

		sourceModel := subscriberSettings.SourceModel
		if err := sourceModel.PadFromConfig(config); err != nil {
			return nil, fmt.Errorf("can not pad source model for subscriber %s: %w", name, err)
		}

		modelId := sourceModel.String()
		result[inputKey] = append(result[inputKey], modelId)
	}

	for key := range result {
		slices.Sort(result[key])
	}

	return result, nil
}

func getInputKeyForSubscriber(config cfg.Config, name string, subscriberSettings *SubscriberSettings) (string, error) {
	inputKey, err := getInputConfigKey(config, name, subscriberSettings.SourceModel)
	if err != nil {
		return "", fmt.Errorf("can not get input key for subscriber %s: %w", name, err)
	}

	return inputKey, nil
}

func processSubscriberConfig(config cfg.GosoConf, name string, subscriberSettings *SubscriberSettings, modelIds []string) error {
	var consumerSettings stream.ConsumerSettings
	var ok bool
	var err error
	var consumerName string
	var inputPostProcessor SubscriberInputConfigPostProcessor
	var outputPostProcessor SubscriberOutputConfigPostProcessor
	var inputOption, outputOption cfg.Option

	subscriberKey := GetSubscriberConfigKey(name)

	if consumerSettings, err = cfg.GetDefaults[stream.ConsumerSettings](config); err != nil {
		return fmt.Errorf("can not unmarshal consumer settings for subscriber %s: %w", name, err)
	}

	if consumerName, err = GetSubscriberFQN(config, name, subscriberSettings.SourceModel); err != nil {
		return fmt.Errorf("can not get subscriber fqn for subscriber %s: %w", name, err)
	}

	consumerSettings.Input = consumerName
	// Shared Kafka topics also contain models this consumer does not subscribe to.
	if subscriberSettings.Input == stream.InputTypeKafka && subscriberSettings.SourceModel.Shared {
		consumerSettings.IgnoreOnGetModelError.UnknownModel = true
	}

	consumerKey := stream.ConfigurableConsumerKey(consumerName)

	configOptions := []cfg.Option{
		cfg.WithConfigSetting(consumerKey, &consumerSettings, cfg.SkipExisting),
		cfg.WithConfigSetting(subscriberKey, subscriberSettings),
	}

	if inputPostProcessor, ok = subscriberInputConfigPostProcessors[subscriberSettings.Input]; ok {
		if inputOption, err = inputPostProcessor(config, name, subscriberSettings, modelIds); err != nil {
			return fmt.Errorf("can not process input config for subscriber %s: %w", name, err)
		}

		configOptions = append(configOptions, inputOption)
	}

	if outputPostProcessor, ok = subscriberOutputConfigPostProcessors[subscriberSettings.Output]; ok {
		if outputOption, err = outputPostProcessor(config, name, subscriberSettings); err != nil {
			return fmt.Errorf("can not process output config for subscriber %s: %w", name, err)
		}

		configOptions = append(configOptions, outputOption)
	}

	if err := config.Option(configOptions...); err != nil {
		return fmt.Errorf("can not apply config settings for subscriber %s: %w", name, err)
	}

	return nil
}

func snsSubscriberInputConfigPostProcessor(config cfg.GosoConf, name string, subscriberSettings *SubscriberSettings, modelIds []string) (cfg.Option, error) {
	var inputSettings stream.SnsInputConfiguration
	var err error
	var inputKey string

	sourceModel := subscriberSettings.SourceModel
	if inputKey, err = getInputConfigKey(config, name, sourceModel); err != nil {
		return nil, fmt.Errorf("can not get input key for subscriber %s: %w", name, err)
	}

	consumerId := sourceModel.Name
	topicId := sourceModel.Name

	if sourceModel.Shared {
		topicId = sharedName
	}

	if subscriberSettings.TargetModel.Shared {
		consumerId = sharedName
	}

	if inputSettings, err = cfg.GetDefaults[stream.SnsInputConfiguration](config); err != nil {
		return cfg.WithConfigSetting(inputKey, nil, cfg.SkipExisting), nil
	}

	inputSettings.ConsumerId = consumerId
	inputSettings.Targets = []stream.SnsInputTargetConfiguration{
		{
			ResourceIdentifier: cfg.ResourceIdentifier{
				Env:         sourceModel.Env,
				Application: sourceModel.Application,
				Tags:        cfg.Tags(sourceModel.Tags),
			},
			TopicId:      topicId,
			FilterPolicy: buildSubscriberFilterPolicy(modelIds),
		},
	}

	return cfg.WithConfigSetting(inputKey, &inputSettings, cfg.SkipExisting), nil
}

func kafkaSubscriberInputConfigPostProcessor(config cfg.GosoConf, name string, subscriberSettings *SubscriberSettings, _ []string) (cfg.Option, error) {
	var inputSettings stream.KafkaInputConfiguration
	var err error
	var inputKey string

	sourceModel := subscriberSettings.SourceModel
	if inputKey, err = getInputConfigKey(config, name, sourceModel); err != nil {
		return nil, fmt.Errorf("can not get input key for subscriber %s: %w", name, err)
	}

	if inputSettings, err = cfg.GetDefaults[stream.KafkaInputConfiguration](config); err != nil {
		return cfg.WithConfigSetting(inputKey, nil, cfg.SkipExisting), nil
	}

	inputSettings.Tags = sourceModel.Tags
	inputSettings.Application = sourceModel.Application
	inputSettings.GroupId = sourceModel.Name
	if sourceModel.Shared {
		inputSettings.GroupId = sharedName
	}
	inputSettings.TopicId = inputSettings.GroupId
	inputSettings.ProcessingMode = kafkaConsumer.ProcessingModeOrdered

	return cfg.WithConfigSetting(inputKey, &inputSettings, cfg.SkipExisting), nil
}

func kinesisSubscriberInputConfigPostProcessor(config cfg.GosoConf, name string, subscriberSettings *SubscriberSettings, _ []string) (cfg.Option, error) {
	var inputSettings stream.KinesisInputConfiguration
	var err error
	var inputKey string

	sourceModel := subscriberSettings.SourceModel
	if inputKey, err = getInputConfigKey(config, name, sourceModel); err != nil {
		return nil, fmt.Errorf("can not get input key for subscriber %s: %w", name, err)
	}

	streamName := sourceModel.Name
	if sourceModel.Shared {
		streamName = sharedName
	}

	if inputSettings, err = cfg.GetDefaults[stream.KinesisInputConfiguration](config); err != nil {
		return cfg.WithConfigSetting(inputKey, nil, cfg.SkipExisting), nil
	}

	inputSettings.Tags = sourceModel.Tags
	inputSettings.Name = sourceModel.Name
	inputSettings.StreamName = streamName

	return cfg.WithConfigSetting(inputKey, &inputSettings, cfg.SkipExisting), nil
}

func kvstoreSubscriberOutputConfigPostProcessor(config cfg.GosoConf, name string, subscriberSettings *SubscriberSettings) (cfg.Option, error) {
	var kvstoreSettings kvstore.ChainConfiguration
	var err error

	kvstoreKey := kvstore.GetConfigurableKey(name)

	if kvstoreSettings, err = cfg.GetDefaults[kvstore.ChainConfiguration](config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal default kvstore configuration for subscriber %q: %w", name, err)
	}

	// Pad the ModelId from config to fill in any missing fields
	modelId := subscriberSettings.TargetModel.ModelId
	if err := modelId.PadFromConfig(config); err != nil {
		return nil, fmt.Errorf("failed to pad model id from config for subscriber %q: %w", name, err)
	}

	kvstoreSettings.ModelId = modelId
	kvstoreSettings.Elements = []string{kvstore.TypeRedis, kvstore.TypeDdb}

	return cfg.WithConfigSetting(kvstoreKey, &kvstoreSettings, cfg.SkipExisting), nil
}

func buildSubscriberFilterPolicy(modelIds []string) map[string][]string {
	if len(modelIds) == 0 {
		return nil
	}

	return map[string][]string{
		AttributeModelId: modelIds,
	}
}

func GetSubscriberFQN(config cfg.Config, name string, sourceModel SubscriberModel) (string, error) {
	if !sourceModel.Shared {
		return fmt.Sprintf("subscriber-%s", name), nil
	}

	if err := sourceModel.PadFromConfig(config); err != nil {
		return "", fmt.Errorf("failed to pad source model from config: %w", err)
	}

	domain := sourceModel.DomainString()
	domain = strings.ReplaceAll(domain, ".", "-")

	return fmt.Sprintf("subscriber-%s-%s", domain, sharedName), nil
}

func getInputConfigKey(config cfg.Config, name string, sourceModel SubscriberModel) (string, error) {
	var err error
	var inputName string

	if inputName, err = GetSubscriberFQN(config, name, sourceModel); err != nil {
		return "", fmt.Errorf("failed to get subscriber fqn: %w", err)
	}

	return stream.ConfigurableInputKey(inputName), nil
}

func GetSubscriberConfigKey(name string) string {
	return fmt.Sprintf("%s.%s", ConfigKeyMdlSubSubscribers, name)
}

func GetSubscriberOutputConfigKey(name string) string {
	return fmt.Sprintf("%s.output", GetSubscriberConfigKey(name))
}

func UnmarshalSubscriberSourceModel(config cfg.Config, name string) (SubscriberModel, error) {
	var sourceModel SubscriberModel
	var err error

	key := fmt.Sprintf("%s.source", GetSubscriberConfigKey(name))

	if sourceModel, err = cfg.GetSettings[SubscriberModel](config, key); err != nil {
		return SubscriberModel{}, fmt.Errorf("failed to unmarshal subscriber source model: %w", err)
	}

	if sourceModel.Name == "" {
		sourceModel.Name = name
	}

	return sourceModel, nil
}
