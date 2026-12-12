package mdlsub

import (
	"fmt"
	"reflect"
	"time"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/mapx"
	"github.com/justtrackio/gosoline/pkg/stream"
)

func mergeSubscriberConsumerOverrides(config cfg.Config, previous, consumer string, consumers map[string]map[string]any) error {
	previousKey := stream.ConfigurableConsumerKey(previous)
	if !config.HasPrefix(previousKey) {
		return nil
	}
	schema, err := subscriberConsumerSchema()
	if err != nil {
		return err
	}
	overrides, err := readSubscriberConsumerOverrides(config, previousKey, schema)
	if err != nil {
		return err
	}
	if len(overrides) == 0 {
		return nil
	}
	consumerKey := stream.ConfigurableConsumerKey(consumer)
	merged, exists := consumers[consumerKey]
	if !exists {
		if merged, err = readSubscriberConsumerOverrides(config, consumerKey, schema); err != nil {
			return err
		}
		consumers[consumerKey] = merged
	}
	for field, value := range overrides {
		if existing, exists := merged[field]; exists && !reflect.DeepEqual(existing, value) {
			return fmt.Errorf("conflicting consumer setting %q while consolidating %q into %q", field, previous, consumer)
		}
		merged[field] = value
	}

	return nil
}

func subscriberConsumerSchema() (map[string]any, error) {
	settings := &mapx.StructSettings{FieldTag: "cfg"}
	consumer, err := mapx.NewStruct(&stream.ConsumerSettings{}, settings)
	if err != nil {
		return nil, err
	}
	fields, err := consumer.Read()
	if err != nil {
		return nil, err
	}
	retry, err := mapx.NewStruct(&stream.RetryHandlerSqsSettings{}, settings)
	if err != nil {
		return nil, err
	}
	retryFields, err := retry.Read()
	if err != nil {
		return nil, err
	}
	fields.Merge("retry", retryFields)

	return fields.Msi(), nil
}

func readSubscriberConsumerOverrides(config cfg.Config, key string, schema map[string]any) (map[string]any, error) {
	configured, err := config.GetStringMap(key, map[string]any{})
	if err != nil {
		return nil, err
	}
	// Include schema leaves so environment-only overrides are not lost or treated as defaults.
	fields := mapx.NewMapX(schema)
	fields.Merge(".", configured, cfg.SkipExisting())
	overrides := make(map[string]any)
	if err := collectSubscriberConsumerOverrides(config, key, "", fields.Msi(), overrides); err != nil {
		return nil, err
	}

	return overrides, nil
}

func collectSubscriberConsumerOverrides(config cfg.Config, key, prefix string, fields, overrides map[string]any) error {
	for field, schema := range fields {
		path := field
		if prefix != "" {
			path = prefix + "." + field
		}
		if nested, ok := schema.(map[string]any); ok {
			if err := collectSubscriberConsumerOverrides(config, key, path, nested, overrides); err != nil {
				return err
			}

			continue
		}
		if subscriberConsumerTransportPolicy(path) || !config.IsSet(key+"."+path) {
			continue
		}
		value, err := readSubscriberConsumerValue(config, key+"."+path, schema)
		if err != nil {
			return err
		}
		overrides[path] = value
	}

	return nil
}

func readSubscriberConsumerValue(config cfg.Config, key string, schema any) (any, error) {
	switch schema.(type) {
	case bool:
		return config.GetBool(key)
	case time.Duration:
		return config.GetDuration(key)
	case int, int32, int64:
		return config.GetInt(key)
	case float64:
		return config.GetFloat64(key)
	case string, stream.EncodingType:
		return config.GetString(key)
	default:
		return config.Get(key)
	}
}

func subscriberConsumerTransportPolicy(field string) bool {
	switch field {
	case "input", "ignore_on_get_model_error.unknown_model", "retry.enabled", "retry.type", "retry.queue_id":
		return true
	default:
		return false
	}
}
