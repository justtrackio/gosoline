package mdlsub_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/mdlsub"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/justtrackio/gosoline/pkg/test/suite"
	"github.com/stretchr/testify/require"
)

func TestSubscriberTransportFixtureSuite(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		helper, disableRetry bool
	}{
		{name: "module-factory"},
		{name: "subscribers-helper", helper: true},
		{name: "module-factory-retry-disabled", disableRetry: true},
		{name: "subscribers-helper-retry-disabled", helper: true, disableRetry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			suite.Run(t, &subscriberTransportFixtureSuite{helper: tc.helper, disableRetry: tc.disableRetry})
		})
	}
}

type subscriberTransportFixtureSuite struct {
	suite.Suite
	helper, disableRetry      bool
	constructed               []string
	itemWrites, countryWrites []int
	awsInteractions           atomic.Int64
}

func (s *subscriberTransportFixtureSuite) SetupSuite() []suite.Option {
	t := s.T()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.awsInteractions.Add(1)
		http.Error(w, "unexpected AWS request from an in-memory fixture", http.StatusBadRequest)
	}))
	t.Cleanup(func() {
		server.Close()
		require.Zero(t, s.awsInteractions.Load(), "in-memory fixtures must not provision or use SQS retries")
	})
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
  transport: {input: kafka, source_group: catalog, only: true, retry_queue_id: catalog-entity-retry}
  subscribers:
    item:
      output: transport-fixture-item
      source: {tags: {group: catalog}, shared: true}
    country:
      output: transport-fixture-country
      source: {tags: {group: catalog}, shared: true}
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
		"mcoins.marketing.catalog.country": {
			0: func(context.Context, cfg.Config, log.Logger) (mdlsub.ModelTransformer, error) {
				s.constructed = append(s.constructed, "catalog.country")

				return mdlsub.EraseTransformerTypes[profileModel, profileModel](profileTransformer{}), nil
			},
		},
		"mcoins.marketing.other.unrelated": {
			0: func(context.Context, cfg.Config, log.Logger) (mdlsub.ModelTransformer, error) {
				return nil, errors.New("unrelated transformer constructed")
			},
		},
	}
	mdlsub.AddOutput("transport-fixture-item", profileOutputFactory(make(map[string]string), &s.itemWrites))
	mdlsub.AddOutput("transport-fixture-country", profileOutputFactory(make(map[string]string), &s.countryWrites))
	factory := suite.WithModuleFactory(mdlsub.NewSubscriberFactory(transformers))
	if s.helper {
		factory = suite.WithSubscribers(transformers)
	}

	options := []suite.Option{
		suite.WithConfigFile(configFile),
		suite.WithoutAutoDetectedComponents("localstack"),
		suite.WithConfigMap(map[string]any{
			"cloud": map[string]any{
				"aws": map[string]any{
					"defaults": map[string]any{"credentials": map[string]any{"access_key_id": "test", "secret_access_key": "test"}},
					"sqs":      map[string]any{"clients": map[string]any{"default": map[string]any{"endpoint": server.URL}}},
				},
			},
		}),
		factory,
	}
	if s.disableRetry {
		options = append(options, suite.WithStreamConsumerRetryDisabled)
	}

	return options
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
			}, {
				Body: profileModel{ID: 8},
				Attributes: map[string]string{
					"modelId": "mcoins.marketing.catalog.country",
					"version": "0",
					"type":    mdlsub.TypeCreate,
				},
			}},
		},
		Assert: func() error {
			require.Equal(s.T(), []int{7}, s.itemWrites)
			require.Equal(s.T(), []int{8}, s.countryWrites)
			require.ElementsMatch(s.T(), []string{"catalog.item", "catalog.country"}, s.constructed)
			require.Zero(s.T(), s.awsInteractions.Load())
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
