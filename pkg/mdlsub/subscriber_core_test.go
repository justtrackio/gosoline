package mdlsub_test

import (
	"testing"

	"github.com/justtrackio/gosoline/pkg/mdl"
	"github.com/justtrackio/gosoline/pkg/mdlsub"
	"github.com/justtrackio/gosoline/pkg/mdlsub/mocks"
	"github.com/justtrackio/gosoline/pkg/test/matcher"
	"github.com/stretchr/testify/suite"
)

func TestSubscriberCoreTestSuite(t *testing.T) {
	suite.Run(t, new(SubscriberCoreTestSuite))
}

type SubscriberCoreTestSuite struct {
	suite.Suite
	core    mdlsub.SubscriberCore
	modelId mdl.ModelId
}

func (s *SubscriberCoreTestSuite) SetupTest() {
	s.core = mdlsub.NewSubscriberCoreWithInterfaces(transformers, outputs)
	s.modelId = mdl.ModelId{
		Name: "testModel",
		Tags: map[string]string{
			"project": "justtrack",
			"family":  "gosoline",
			"group":   "mdlsub",
		},
		DomainPattern: "{app.tags.project}.{app.tags.family}.{app.tags.group}",
	}
}

func (s *SubscriberCoreTestSuite) TestTransform_SelectsByOperation() {
	input := TestInput{Id: 42}
	model := TestModel{Id: 42}
	legacy := mocks.NewTypedTransformer[TestInput, TestModel](s.T())
	legacy.EXPECT().Transform(matcher.Context, input).Return(&model, nil).Once()
	transformer := mocks.NewTypedDeleteTransformer[TestInput, TestModel](s.T())
	transformer.EXPECT().Transform(matcher.Context, input).Return(&model, nil).Twice()
	transformer.EXPECT().TransformDelete(matcher.Context, input).Return(nil, nil).Once()

	core := mdlsub.NewSubscriberCoreWithInterfaces(mdlsub.ModelTransformers{
		s.modelId.String(): {
			1: mdlsub.EraseTransformerTypes(legacy),
			2: mdlsub.EraseTransformerTypes(transformer),
		},
	}, nil)

	for _, tc := range []struct {
		version int
		op      string
		want    mdlsub.Model
	}{
		{1, mdlsub.TypeDelete, model},
		{2, mdlsub.TypeCreate, model},
		{2, mdlsub.TypeUpdate, model},
		{2, mdlsub.TypeDelete, nil},
	} {
		spec := &mdlsub.ModelSpecification{
			ModelId:  s.modelId.String(),
			Version:  tc.version,
			CrudType: tc.op,
		}
		result, err := core.Transform(s.T().Context(), spec, &input)
		s.Require().NoError(err, "%s", spec)
		s.Equal(tc.want, result, "%s", spec)
	}
}

func (s *SubscriberCoreTestSuite) TestGetLatestModelIdVersion() {
	version, err := s.core.GetLatestModelIdVersion(s.modelId)
	s.NoError(err)
	s.Equal(2, version)
}

func (s *SubscriberCoreTestSuite) TestGetLatestModelIdMissingModelId() {
	_, err := s.core.GetLatestModelIdVersion(mdl.ModelId{
		Name: "testModel",
		Tags: map[string]string{
			"project": "justtrack",
			"family":  "gosoline",
			"group":   "foobar",
		},
		DomainPattern: "{app.tags.project}.{app.tags.family}.{app.tags.group}",
	})
	s.EqualError(err, "failed to find model transformer for model id justtrack.gosoline.foobar.testModel")
}

func (s *SubscriberCoreTestSuite) TestGetLatestModelIdMissingVersions() {
	transformers := mdlsub.ModelTransformers{
		"justtrack.gosoline.mdlsub.testModel": mdlsub.VersionedModelTransformers{},
	}
	core := mdlsub.NewSubscriberCoreWithInterfaces(transformers, outputs)
	_, err := core.GetLatestModelIdVersion(s.modelId)
	s.EqualError(err, "there are no versions available for transformer model id justtrack.gosoline.mdlsub.testModel")
}

var transformers = mdlsub.ModelTransformers{
	"justtrack.gosoline.mdlsub.testModel": mdlsub.VersionedModelTransformers{
		0: mdlsub.EraseTransformerTypes[TestInput, TestModel](TestTransformer{}),
		1: mdlsub.EraseTransformerTypes[TestInput, TestModel](TestTransformer{}),
		2: mdlsub.EraseTransformerTypes[TestInput, TestModel](TestTransformer{}),
	},
}

var outputs = mdlsub.Outputs{
	"justtrack.gosoline.mdlsub.testModel": map[int]mdlsub.Output{
		0: new(mocks.Output),
		1: new(mocks.Output),
		2: new(mocks.Output),
	},
}
