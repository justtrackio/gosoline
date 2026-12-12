package mdlsub

import (
	"testing"

	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/stretchr/testify/require"
)

func TestRegisterSubscriberInputRejectsTransportConflict(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
	}{
		{name: "sns-before-kafka", first: stream.InputTypeSns, second: stream.InputTypeKafka},
		{name: "kafka-before-sns", first: stream.InputTypeKafka, second: stream.InputTypeSns},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs := make(map[string]string)
			first := &SubscriberSettings{Input: tc.first, SourceModel: SubscriberModel{Shared: true}}
			second := &SubscriberSettings{Input: tc.second, SourceModel: SubscriberModel{Shared: true}}
			isNew, err := registerSubscriberInput(inputs, "subscriber-domain-publisher", first)
			require.NoError(t, err)
			require.True(t, isNew)
			isNew, err = registerSubscriberInput(inputs, "subscriber-domain-publisher", second)
			require.ErrorContains(t, err, "conflicting input transports")
			require.ErrorContains(t, err, tc.first)
			require.ErrorContains(t, err, tc.second)
			require.False(t, isNew)
			require.Equal(t, map[string]string{"subscriber-domain-publisher": tc.first}, inputs)
			require.False(t, first.TargetModel.Shared)
			require.False(t, second.TargetModel.Shared)
		})
	}
}

func TestRegisterSubscriberInputDuplicateRules(t *testing.T) {
	for _, tc := range []struct {
		name, input                string
		sharedSource, sharedTarget bool
		accept                     bool
	}{
		{name: "shared-kafka-private-targets", input: stream.InputTypeKafka, sharedSource: true, accept: true},
		{name: "shared-sns-private-targets", input: stream.InputTypeSns, sharedSource: true},
		{name: "shared-sns-shared-targets", input: stream.InputTypeSns, sharedSource: true, sharedTarget: true, accept: true},
		{name: "nonshared-kafka", input: stream.InputTypeKafka},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs := make(map[string]string)
			settings := &SubscriberSettings{
				Input:       tc.input,
				SourceModel: SubscriberModel{Shared: tc.sharedSource},
				TargetModel: SubscriberModel{Shared: tc.sharedTarget},
			}
			isNew, err := registerSubscriberInput(inputs, "subscriber-domain-publisher", settings)
			require.NoError(t, err)
			require.True(t, isNew)
			isNew, err = registerSubscriberInput(inputs, "subscriber-domain-publisher", settings)
			require.False(t, isNew)
			if tc.accept {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "duplicate subscriber name")
			}
		})
	}
}
