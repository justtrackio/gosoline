package mdlsub

import (
	"fmt"
	"time"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/cloud/aws"
	"github.com/justtrackio/gosoline/pkg/stream"
)

func init() {
	cfg.AddPostProcessor(8, "gosoline.mdlsub.publisher", PublisherConfigPostProcessor)
}

const sharedName = "publisher"

func sharedKafkaTopicId(config cfg.Config, group string) (string, error) {
	if group == "" {
		return sharedName, nil
	}

	return config.GetString("mdlsub.shared_kafka_topics."+group, sharedName)
}

type publisherOutputTypeHandler func(config cfg.Config, publisherSettings *PublisherSettings, producerSettings *stream.ProducerSettings, clientName string) (stream.BaseOutputConfigurationAware, error)

var publisherOutputTypeHandlers = map[string]publisherOutputTypeHandler{
	stream.OutputTypeInMemory: handlePublisherOutputTypeInMemory,
	stream.OutputTypeKafka:    handlePublisherOutputTypeKafka,
	stream.OutputTypeKinesis:  handlePublisherOutputTypeKinesis,
	stream.OutputTypeSns:      handlePublisherOutputTypeSns,
	stream.OutputTypeSqs:      handlePublisherOutputTypeSqs,
}

func PublisherConfigPostProcessor(config cfg.GosoConf) (bool, error) {
	if !config.IsSet(ConfigKeyMdlSubPublishers) {
		return false, nil
	}

	publishers, err := config.GetStringMap(ConfigKeyMdlSubPublishers)
	if err != nil {
		return false, fmt.Errorf("can not read publisher settings: %w", err)
	}

	for name := range publishers {
		if err := processPublisher(config, name); err != nil {
			return false, err
		}
	}

	return true, nil
}

func processPublisher(config cfg.GosoConf, name string) error {
	var producerSettings stream.ProducerSettings

	publisherKey := getPublisherConfigKey(name)

	publisherSettings, err := readPublisherSetting(config, name)
	if err != nil {
		return fmt.Errorf("can not read publisher settings for %s: %w", name, err)
	}

	producerName := fmt.Sprintf("publisher-%s", name)
	outputName := fmt.Sprintf("publisher-%s", name)

	if publisherSettings.Producer != "" {
		producerName = publisherSettings.Producer
	} else {
		publisherSettings.Producer = producerName
	}

	if producerSettings, err = cfg.GetDefaults[stream.ProducerSettings](config); err != nil {
		return fmt.Errorf("can not unmarshal producer settings for publisher %s: %w", publisherSettings.Name, err)
	}

	if err := publisherSettings.PadFromConfig(config); err != nil {
		return fmt.Errorf("can not pad model id from config for publisher %s: %w", publisherSettings.Name, err)
	}

	modelIdString := publisherSettings.String()

	producerSettings.Output = outputName
	producerSettings.Daemon.MessageAttributes[AttributeModelId] = modelIdString

	outputSettings, clientName, err := buildPublisherOutput(config, publisherSettings, &producerSettings, producerName)
	if err != nil {
		return err
	}

	return applyPublisherConfig(config, publisherSettings, &producerSettings, outputSettings, producerName, outputName, publisherKey, clientName)
}

func buildPublisherOutput(config cfg.GosoConf, publisherSettings *PublisherSettings, producerSettings *stream.ProducerSettings, producerName string) (stream.BaseOutputConfigurationAware, string, error) {
	outputTypeHandler, ok := publisherOutputTypeHandlers[publisherSettings.OutputType]
	if !ok {
		return nil, "", fmt.Errorf("no publisherOutputTypeHandler found for publisher %s and output type %s", publisherSettings.Name, publisherSettings.OutputType)
	}

	clientName := producerName

	outputSettings, err := outputTypeHandler(config, publisherSettings, producerSettings, clientName)
	if err != nil {
		return nil, "", fmt.Errorf("can not handle publisher output type %s for publisher %s: %w", publisherSettings.OutputType, publisherSettings.Name, err)
	}

	return outputSettings, clientName, nil
}

func applyPublisherConfig(
	config cfg.GosoConf,
	publisherSettings *PublisherSettings,
	producerSettings *stream.ProducerSettings,
	outputSettings stream.BaseOutputConfigurationAware,
	producerName, outputName, publisherKey, clientName string,
) error {
	producerKey := stream.ConfigurableProducerKey(producerName)
	outputKey := stream.ConfigurableOutputKey(outputName)

	configOptions := []cfg.Option{
		cfg.WithConfigSetting(producerKey, producerSettings, cfg.SkipExisting),
		cfg.WithConfigSetting(outputKey, outputSettings, cfg.SkipExisting),
		cfg.WithConfigSetting(publisherKey, publisherSettings),
	}

	if producerSettings.Daemon.Enabled {
		// if the producer daemon is enabled, default to infinite retries for it.
		// otherwise, if you have an API or similar, we will only retry for a time
		// fitting the request timeout, but the producer daemon runs in the background,
		// so it isn't bound like this
		awsClientKey := aws.GetDefaultsKey(clientName) + ".backoff.type"
		configOptions = append(configOptions, cfg.WithConfigSetting(awsClientKey, "infinite", cfg.SkipExisting))
	}

	if err := config.Option(configOptions...); err != nil {
		return fmt.Errorf("can not apply config settings for publisher %s: %w", publisherSettings.Name, err)
	}

	return nil
}

func handlePublisherOutputTypeInMemory(config cfg.Config, _ *PublisherSettings, _ *stream.ProducerSettings, _ string) (stream.BaseOutputConfigurationAware, error) {
	var outputSettings stream.InMemoryOutputConfiguration
	var err error

	if outputSettings, err = cfg.GetDefaults[stream.InMemoryOutputConfiguration](config); err != nil {
		return nil, fmt.Errorf("can not unmarshal in-memory output settings: %w", err)
	}

	return &outputSettings, nil
}

func handlePublisherOutputTypeKafka(config cfg.Config, publisherSettings *PublisherSettings, _ *stream.ProducerSettings, _ string) (stream.BaseOutputConfigurationAware, error) {
	var outputSettings stream.KafkaOutputConfiguration
	var err error

	if outputSettings, err = cfg.GetDefaults[stream.KafkaOutputConfiguration](config); err != nil {
		return nil, fmt.Errorf("can not unmarshal kafka output settings for publisher %s: %w", publisherSettings.Name, err)
	}

	outputSettings.ResourceIdentifier = cfg.ResourceIdentifier{
		Env:         publisherSettings.Env,
		Application: publisherSettings.Application,
		Tags:        cfg.Tags(publisherSettings.Tags),
	}
	outputSettings.TopicId = publisherSettings.Name
	outputSettings.Tracing.Enabled = false

	if publisherSettings.Shared {
		if outputSettings.TopicId, err = sharedKafkaTopicId(config, publisherSettings.Tags["group"]); err != nil {
			return nil, err
		}
	}

	return &outputSettings, nil
}

func handlePublisherOutputTypeKinesis(config cfg.Config, publisherSettings *PublisherSettings, producerSettings *stream.ProducerSettings, clientName string) (stream.BaseOutputConfigurationAware, error) {
	var outputSettings stream.KinesisOutputConfiguration
	var err error

	producerSettings.Daemon.Enabled = true
	producerSettings.Daemon.Interval = time.Second
	// kinesis batches have a max size of 5mb. we're using 4.5mb to give it some headroom
	producerSettings.Daemon.BatchMaxSize = 4_500_000
	// kinesis can handle up to 500 records per put records call
	producerSettings.Daemon.BatchSize = 500
	// kinesis limit for 1 record in size is 1mb, so we limit it to 950kb to give it some headroom
	producerSettings.Daemon.AggregationMaxSize = 950_000

	if outputSettings, err = cfg.GetDefaults[stream.KinesisOutputConfiguration](config); err != nil {
		return nil, fmt.Errorf("can not unmarshal kinesis output settings for publisher %s: %w", publisherSettings.Name, err)
	}

	outputSettings.ResourceIdentifier = cfg.ResourceIdentifier{
		Env:         publisherSettings.Env,
		Application: publisherSettings.Application,
		Tags:        cfg.Tags(publisherSettings.Tags),
	}
	outputSettings.ClientName = clientName
	outputSettings.StreamName = publisherSettings.Name
	outputSettings.Tracing.Enabled = false

	return &outputSettings, nil
}

func handlePublisherOutputTypeSns(config cfg.Config, publisherSettings *PublisherSettings, _ *stream.ProducerSettings, clientName string) (stream.BaseOutputConfigurationAware, error) {
	var outputSettings stream.SnsOutputConfiguration
	var err error

	if outputSettings, err = cfg.GetDefaults[stream.SnsOutputConfiguration](config); err != nil {
		return nil, fmt.Errorf("can not unmarshal sns output settings for publisher %s: %w", publisherSettings.Name, err)
	}

	outputSettings.ResourceIdentifier = cfg.ResourceIdentifier{
		Env:         publisherSettings.Env,
		Application: publisherSettings.Application,
		Tags:        cfg.Tags(publisherSettings.Tags),
	}
	outputSettings.TopicId = publisherSettings.Name
	outputSettings.ClientName = clientName

	if publisherSettings.Shared {
		outputSettings.TopicId = sharedName
	}

	return &outputSettings, nil
}

func handlePublisherOutputTypeSqs(config cfg.Config, publisherSettings *PublisherSettings, _ *stream.ProducerSettings, clientName string) (stream.BaseOutputConfigurationAware, error) {
	var outputSettings stream.SqsOutputConfiguration
	var err error

	if outputSettings, err = cfg.GetDefaults[stream.SqsOutputConfiguration](config); err != nil {
		return nil, fmt.Errorf("can not unmarshal sqs output settings for publisher %s: %w", publisherSettings.Name, err)
	}

	outputSettings.ResourceIdentifier = cfg.ResourceIdentifier{
		Env:         publisherSettings.Env,
		Application: publisherSettings.Application,
		Tags:        cfg.Tags(publisherSettings.Tags),
	}
	outputSettings.QueueId = publisherSettings.Name
	outputSettings.ClientName = clientName

	if publisherSettings.Shared {
		outputSettings.QueueId = sharedName
	}

	return &outputSettings, nil
}

func getPublisherConfigKey(name string) string {
	return fmt.Sprintf("%s.%s", ConfigKeyMdlSubPublishers, name)
}

func readPublisherSetting(config cfg.Config, name string) (*PublisherSettings, error) {
	var settings PublisherSettings
	var err error

	publisherKey := getPublisherConfigKey(name)

	if settings, err = cfg.GetSettings[PublisherSettings](config, publisherKey); err != nil {
		return nil, fmt.Errorf("failed to unmarshal publisher settings for %s: %w", name, err)
	}

	if settings.Name == "" {
		settings.Name = name
	}

	return &settings, nil
}
