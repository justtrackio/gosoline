package mdlsub_test

import (
	"testing"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/mdlsub"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/stretchr/testify/require"
)

func TestSubscriberFactoryRejectsConflictingInputs(t *testing.T) {
	transformer := mdlsub.NewGenericTransformer[profileModel, profileModel](profileTransformer{})
	factory := mdlsub.NewSubscriberFactory(mdlsub.TransformerMapTypeVersionFactories{
		"mcoins.marketing.catalog.client":  {0: transformer},
		"mcoins.marketing.catalog.country": {0: transformer},
	})
	for _, tc := range []struct {
		name      string
		override  cfg.Option
		want      []string
		noOutputs bool
	}{
		{
			name:      "duplicate canonical model",
			override:  cfg.WithConfigSetting("mdlsub.subscribers.country.source.name", "client"),
			want:      []string{"duplicate source model", "mcoins.marketing.catalog.client"},
			noOutputs: true,
		},
		{
			name:     "different persistence grace periods",
			override: cfg.WithConfigSetting("mdlsub.subscribers.country.persist_grace_time", "2s"),
			want:     []string{"conflicting persist_grace_time", transportConsumer, "2s", "1s"},
		},
		{
			name:     "different transports",
			override: cfg.WithConfigSetting("mdlsub.subscribers.country.input", stream.InputTypeSns),
			want:     []string{"conflicting input transports", transportConsumer, "sns", "kafka"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := subscriberProfileConfig(t, false)
			require.NoError(t, config.Option(
				cfg.WithConfigSetting("mdlsub.subscribers.client-v0.input", stream.InputTypeKafka),
				cfg.WithConfigSetting("mdlsub.subscribers.client-v0.persist_grace_time", "1s"),
				cfg.WithConfigSetting("mdlsub.subscribers.country.input", stream.InputTypeKafka),
				tc.override,
			))
			outputs := make(map[string]string)
			var writes []int
			mdlsub.AddOutput("transport-profile-store", profileOutputFactory(outputs, &writes))
			mdlsub.AddOutput("transport-profile-cleanup", profileOutputFactory(outputs, &writes))

			modules, err := factory(appctx.WithContainer(t.Context()), config, log.NewLogger())
			require.Nil(t, modules)
			for _, message := range tc.want {
				require.ErrorContains(t, err, message)
			}
			if tc.noOutputs {
				require.Empty(t, outputs, "duplicate sources must fail before output initialization")
			}
		})
	}
}
