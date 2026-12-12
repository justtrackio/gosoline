package mdlsub_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/mdlsub"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/justtrackio/gosoline/pkg/test/suite"
	"github.com/stretchr/testify/require"
)

func TestSubscriberTransportFixtureSuite(t *testing.T) {
	for _, helper := range []bool{false, true} {
		name := "module-factory"
		if helper {
			name = "subscribers-helper"
		}
		t.Run(name, func(t *testing.T) {
			suite.Run(t, &subscriberTransportFixtureSuite{helper: helper})
		})
	}
}

type subscriberTransportFixtureSuite struct {
	suite.Suite
	helper      bool
	constructed []string
	persisted   []int
}

func (s *subscriberTransportFixtureSuite) SetupSuite() []suite.Option {
	configFile := filepath.Join(s.T().TempDir(), "subscriber.yml")
	require.NoError(s.T(), os.WriteFile(configFile, []byte(`
app:
  env: test
  name: subscriber
  namespace: "{app.env}-{app.tags.group}"
  tags: {project: mcoins, family: marketing, group: consumer}
  model_id:
    domain_pattern: "{app.tags.project}.{app.tags.family}.{app.tags.group}"
mdlsub:
  transport: {input: kafka, source_group: catalog, only: true}
  subscribers:
    item:
      output: transport-fixture-store
      source: {tags: {group: catalog}, shared: true}
      target: {shared: true}
    unrelated:
      output: must-not-be-created
      source: {tags: {group: other}}
`), 0o600))
	transformers := mdlsub.TransformerMapTypeVersionFactories{
		"mcoins.marketing.catalog.item": {
			0: func(context.Context, cfg.Config, log.Logger) (mdlsub.ModelTransformer, error) {
				s.constructed = append(s.constructed, "catalog.item")

				return mdlsub.EraseTransformerTypes[profileModel, profileModel](profileTransformer{}), nil
			},
		},
		"mcoins.marketing.other.unrelated": {
			0: func(context.Context, cfg.Config, log.Logger) (mdlsub.ModelTransformer, error) {
				return nil, errors.New("unrelated transformer constructed")
			},
		},
	}
	mdlsub.AddOutput("transport-fixture-store", profileOutputFactory(make(map[string]string), &s.persisted))
	factory := suite.WithModuleFactory(mdlsub.NewSubscriberFactory(transformers))
	if s.helper {
		factory = suite.WithSubscribers(transformers)
	}

	return []suite.Option{
		suite.WithConfigFile(configFile),
		suite.WithoutAutoDetectedComponents("localstack"),
		suite.WithStreamConsumerRetryDisabled,
		factory,
	}
}

func (s *subscriberTransportFixtureSuite) TestSelected() *suite.StreamTestCase {
	return &suite.StreamTestCase{
		Input: map[string][]suite.StreamTestCaseInput{
			transportConsumer: {{
				Body: profileModel{ID: 7},
				Attributes: map[string]string{
					"modelId": "mcoins.marketing.catalog.item",
					"version": "0",
					"type":    mdlsub.TypeCreate,
				},
			}},
		},
		Assert: func() error {
			require.Equal(s.T(), []int{7}, s.persisted)
			require.Equal(s.T(), []string{"catalog.item"}, s.constructed)
			inputType, err := s.Env().Config().GetString(stream.ConfigurableInputKey(transportConsumer) + ".type")
			require.NoError(s.T(), err)
			require.Equal(s.T(), stream.InputTypeInMemory, inputType)
			retry, err := s.Env().Config().GetBool(stream.ConfigurableConsumerRetryKey(transportConsumer) + ".enabled")
			require.NoError(s.T(), err)
			require.False(s.T(), retry)

			return nil
		},
	}
}
