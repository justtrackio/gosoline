package mdlsub_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/justtrackio/gosoline/pkg/mdlsub"
	"github.com/justtrackio/gosoline/pkg/test/suite"
	"github.com/stretchr/testify/require"
)

func TestSubscriberTransportFixtureSuite(t *testing.T) {
	t.Run("module-factory", func(t *testing.T) {
		suite.Run(t, &subscriberTransportFixtureSuite{})
	})
	t.Run("subscribers-helper", func(t *testing.T) {
		suite.Run(t, &subscriberTransportFixtureSuite{helper: true})
	})
}

type subscriberTransportFixtureSuite struct {
	suite.Suite
	helper                    bool
	itemWrites, countryWrites []int
}

func (s *subscriberTransportFixtureSuite) SetupSuite() []suite.Option {
	t := s.T()
	var awsInteractions atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		awsInteractions.Add(1)
		http.Error(w, "unexpected AWS request from an in-memory fixture", http.StatusBadRequest)
	}))
	t.Cleanup(func() {
		server.Close()
		require.Zero(t, awsInteractions.Load(), "in-memory fixtures must not provision or use SQS retries")
	})
	config := fmt.Sprintf(`
app:
  env: test
  name: subscriber
  namespace: "{app.env}-{app.tags.group}"
  tags: {project: mcoins, family: marketing, group: consumer}
  model_id:
    domain_pattern: "{app.tags.project}.{app.tags.family}.{app.tags.group}"
mdlsub:
  subscribers:
    item:
      input: kafka
      output: transport-fixture-item
      source: {tags: {group: catalog}, shared: true}
    country:
      input: kafka
      output: transport-fixture-country
      source: {tags: {group: catalog}, shared: true}
stream:
  consumer:
    subscriber-mcoins-marketing-catalog-publisher:
      retry: {enabled: true, queue_id: catalog-entity-retry}
cloud:
  aws:
    defaults:
      credentials: {access_key_id: test, secret_access_key: test}
    sqs:
      clients:
        default: {endpoint: %q}
`, server.URL)
	transformer := mdlsub.NewGenericTransformer[profileModel, profileModel](profileTransformer{})
	transformers := mdlsub.TransformerMapTypeVersionFactories{
		"mcoins.marketing.catalog.item":    {0: transformer},
		"mcoins.marketing.catalog.country": {0: transformer},
	}
	mdlsub.AddOutput("transport-fixture-item", profileOutputFactory(nil, &s.itemWrites))
	mdlsub.AddOutput("transport-fixture-country", profileOutputFactory(nil, &s.countryWrites))
	factory := suite.WithModuleFactory(mdlsub.NewSubscriberFactory(transformers))
	if s.helper {
		factory = suite.WithSubscribers(transformers)
	}

	return []suite.Option{
		suite.WithConfigBytes([]byte(config), "yml"),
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

			return nil
		},
	}
}
