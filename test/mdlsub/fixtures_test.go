//go:build integration && fixtures

package mdlsub

import (
	"testing"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/ddb"
	"github.com/justtrackio/gosoline/pkg/mdl"
	"github.com/justtrackio/gosoline/pkg/mdlsub"
	"github.com/justtrackio/gosoline/pkg/test/suite"
)

func TestFixturesTestSuite(t *testing.T) {
	suite.Run(t, new(FixturesTestSuite))
}

func TestWiremockFixturesTestSuite(t *testing.T) {
	fixtures := new(FixturesTestSuite)
	suite.Run(t, fixtures,
		suite.WithConfigMap(map[string]any{
			"test.components.wiremock.default.mocks": []string{"testdata/mocks/fixture_requests.json"},
		}),
		suite.WithEnvSetup(func() error {
			wiremock := fixtures.Env().Wiremock("default")
			fixtures.Equal("http://"+wiremock.GetHost()+":"+wiremock.GetPort(), wiremock.Address())

			return fixtures.Env().Config().Option(cfg.WithConfigMap(map[string]any{
				"fixtures.providers.default.host": wiremock.Address(),
			}))
		}),
	)
}

type FixturesTestSuite struct {
	suite.Suite
	repo ddb.Repository
}

func (s *FixturesTestSuite) SetupSuite() []suite.Option {
	return []suite.Option{
		suite.WithLogLevel("debug"),
		suite.WithConfigFile("config.dist.yml"),
		suite.WithModuleFactory(mdlsub.NewSubscriberFactory(transformers)),
		suite.WithFixtureSetFactory(mdlsub.FixtureSetFactory(transformers)),
		suite.WithEnvSetup(func() error {
			mmockAddress := s.Env().Mmock("default").Address()
			config := s.Env().Config()

			return config.Option(cfg.WithConfigMap(map[string]any{
				"fixtures.providers.default.host": mmockAddress,
			}))
		}),
	}
}

func (s *FixturesTestSuite) SetupTest() (err error) {
	s.repo, err = s.Env().Localstack("default").DdbRepository(&ddb.Settings{
		ModelId: mdl.ModelId{
			Name: "testModel",
			Env:  "test",
			Tags: map[string]string{
				"project": "justtrack",
				"family":  "gosoline",
				"group":   "mdlsub",
			},
		},
		Main: ddb.MainSettings{
			Model: TestModel{},
		},
	})

	return
}

func (s *FixturesTestSuite) TestSuccess(app suite.AppUnderTest) {
	app.Stop()

	act := &TestModel{}
	exp := &TestModel{
		Id:   1,
		Name: "foo",
	}

	ctx := s.Env().Context()
	qry := s.repo.GetItemBuilder().WithHash(1)
	_, err := s.repo.GetItem(ctx, qry, act)

	s.NoError(err)
	s.Equal(exp, act)
}
