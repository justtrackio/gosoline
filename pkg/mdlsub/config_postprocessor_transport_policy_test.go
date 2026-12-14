package mdlsub_test

import (
	"strings"
	"testing"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/stretchr/testify/require"
)

func TestSubscriberTransportRejectsDedicatedSource(t *testing.T) {
	config := subscriberProfileConfig(t, false)
	require.NoError(t, config.Option(
		cfg.WithConfigSetting("mdlsub.transport.input", "kafka"),
		cfg.WithConfigSetting("mdlsub.subscribers.country.source.shared", false),
	))
	require.ErrorContains(t, applySubscriberTransport(config), "country.source.shared")
}

func TestSubscriberTransportRejectsCompetingReaders(t *testing.T) {
	config := subscriberProfileConfig(t, false)
	require.NoError(t, config.Option(
		cfg.WithConfigSetting("mdlsub.transport.input", "kafka"),
		cfg.WithConfigSetting("mdlsub.subscribers.country.source.tags.project", "other"),
	))
	err := applySubscriberTransport(config)
	require.ErrorContains(t, err, "one shared consumer")
	require.ErrorContains(t, err, transportConsumer)
	require.ErrorContains(t, err, "subscriber-other-marketing-catalog-publisher")
}

func TestSubscriberTransportRejectsConflictingEnvironment(t *testing.T) {
	consumer := stream.ConfigurableConsumerKey(transportConsumer)
	input := stream.ConfigurableInputKey(transportConsumer)
	for key, value := range map[string]string{
		"mdlsub.subscribers.country.input":         "sns",
		"mdlsub.subscribers.country.source.shared": "false",
		consumer + ".input":                        "old-sns",
		consumer + ".retry.enabled":                "false",
		consumer + ".retry.queue_id":               "unrelated",
		input + ".type":                            "inMemory",
		input + ".topic_id":                        "other",
		input + ".processing_mode":                 "unordered",
		input + ".start_offset":                    "last",
	} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(strings.ToUpper(cfg.DefaultEnvKeyReplacer.Replace(key)), value)
			config := subscriberProfileConfig(t, false)
			require.NoError(t, config.Option(cfg.WithConfigSetting("mdlsub.transport.input", "kafka")))
			require.ErrorContains(t, applySubscriberTransport(config), key)
		})
	}
}
