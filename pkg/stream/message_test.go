package stream_test

import (
	"context"
	"encoding/base64"
	"maps"
	"testing"
	"time"

	"github.com/justtrackio/gosoline/pkg/cloud/aws/sqs"
	sqsMocks "github.com/justtrackio/gosoline/pkg/cloud/aws/sqs/mocks"
	"github.com/justtrackio/gosoline/pkg/encoding/json"
	logMocks "github.com/justtrackio/gosoline/pkg/log/mocks"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kgo"
)

func TestKafkaMessageSurvivesSqsRetry(t *testing.T) {
	record := kgo.Record{
		// Schema registry framing followed by an Avro bytes value.
		Value: []byte{0, 0, 0, 0, 42, 4, 0xff, 0x80},
		Key:   []byte("record-key"),
		Headers: []kgo.RecordHeader{
			{Key: "text", Value: []byte("valid UTF-8")},
		},
	}
	message := stream.KafkaToGosoMessage(record)
	before := maps.Clone(message.Attributes)
	logger := logMocks.NewLoggerMock(logMocks.WithMockAll, logMocks.WithTestingT(t))
	queue := sqsMocks.NewQueue(t)
	queue.EXPECT().Send(t.Context(), mock.Anything).RunAndReturn(func(_ context.Context, sent *sqs.Message) error {
		received, err := stream.MessageUnmarshaller(sent.Body)
		require.NoError(t, err)
		restored, err := stream.NewKafkaMessage(received)
		require.NoError(t, err)
		require.Equal(t, record.Value, restored.Value)
		require.Equal(t, record.Key, restored.Key)
		require.Equal(t, message.Attributes, received.Attributes)

		return nil
	}).Once()
	output := stream.NewSqsOutputWithInterfaces(logger, queue, &stream.SqsOutputSettings{})
	retry := stream.NewRetryHandlerSqsWithInterfaces(output, &stream.RetryHandlerSqsSettings{
		RetryHandlerSettings: stream.RetryHandlerSettings{After: time.Second},
	})
	require.NoError(t, retry.Put(t.Context(), message))

	for key, value := range before {
		require.Equal(t, value, message.Attributes[key])
	}
}

func TestMessageAggregateRoundTrip(t *testing.T) {
	original := []*stream.Message{
		stream.NewMessage("hello\x00世界", map[string]string{"text": "valid UTF-8"}),
		stream.NewMessage("\xff\x80"),
		stream.NewMessage("/4A="),
	}
	wire, err := json.Marshal(original)
	require.NoError(t, err)
	var restored []*stream.Message
	require.NoError(t, json.Unmarshal(wire, &restored))
	require.Equal(t, original, restored)
}

func TestMessageWireFormat(t *testing.T) {
	message := stream.Message{Body: "hello", Attributes: map[string]string{"foo": "bar"}}
	wire, err := message.MarshalToString()
	require.NoError(t, err)
	require.JSONEq(t, `{"attributes":{"foo":"bar"},"body":"hello"}`, wire)

	// A pre-transition reader sees the same body and attributes on the wire.
	type legacyMessage struct {
		Attributes map[string]string `json:"attributes"`
		Body       string            `json:"body"`
	}

	var legacy legacyMessage
	require.NoError(t, json.Unmarshal([]byte(wire), &legacy))
	require.Equal(t, message.Body, legacy.Body)
	require.Equal(t, message.Attributes, legacy.Attributes)

	var received stream.Message
	require.NoError(t, received.UnmarshalFromString(wire))
	require.Equal(t, message, received)
	require.NoError(t, received.UnmarshalFromString(`{"attributes":{"foo":"bar"},"body":"hello"}`))
	require.Equal(t, message, received)

	for _, invalid := range []string{
		`{"attributes":{"number":42},"body":"hello"}`,
		`{"attributes":{"bool":true},"body":"hello"}`,
		`{"attributes":{},"body":42}`,
		`{"attributes":{},"body":true}`,
		`{"attributes":{"goso.body.base64":"true"},"body":"invalid!"}`,
		`{"attributes":{"goso.body.base64":"false"},"body":"hello"}`,
	} {
		require.Error(t, received.UnmarshalFromString(invalid))
	}
}

func TestMessageBinaryBodyWireFormat(t *testing.T) {
	message := stream.Message{
		Attributes: map[string]string{stream.AttributeEncoding: stream.EncodingAvro.String()},
		Body:       "\xff\x80",
	}
	wire, err := message.MarshalToBytes()
	require.NoError(t, err)
	require.JSONEq(t, `{"attributes":{"encoding":"application/avro","goso.body.base64":"true"},"body":"/4A="}`, string(wire))
	require.Equal(t, "\xff\x80", message.Body)
	require.NotContains(t, message.Attributes, stream.AttributeBodyBase64)

	var restored stream.Message
	require.NoError(t, restored.UnmarshalFromBytes(wire))
	require.Equal(t, message, restored)
}

func TestMessageEscapesCharactersExcludedBySqs(t *testing.T) {
	message := stream.Message{Body: "a\ufffe\uffffb"}
	wire, err := message.MarshalToString()
	require.NoError(t, err)
	require.Contains(t, wire, `"body":"a\ufffe\uffffb"`)
	require.NotContains(t, wire, stream.AttributeBodyBase64)

	restored, err := stream.MessageUnmarshaller(&wire)
	require.NoError(t, err)
	require.Equal(t, message, *restored)
}

func TestMessageBodyRoundTrip(t *testing.T) {
	for _, attributes := range []map[string]string{nil, {stream.AttributeEncoding: stream.EncodingAvro.String()}} {
		message := stream.Message{Body: "hello\x00世界", Attributes: attributes}
		before := maps.Clone(attributes)

		for range 2 {
			wire, err := message.MarshalToBytes()
			require.NoError(t, err)
			var envelope stream.Message
			require.NoError(t, json.Unmarshal(wire, &envelope))
			require.Equal(t, message, envelope)
			require.Equal(t, before, message.Attributes)

			var restored stream.Message
			require.NoError(t, restored.UnmarshalFromBytes(wire))
			require.Equal(t, message, restored)
		}
	}
}

func TestMessageAlreadyBase64Encoded(t *testing.T) {
	for _, attributes := range []map[string]string{{}, {"goso.retry.sqs": "true"}} {
		message := stream.NewMessage("/4A=", attributes, map[string]string{stream.AttributeBodyBase64: "true"})
		wire, err := message.MarshalToString()
		require.NoError(t, err)
		require.Contains(t, wire, `"body":"/4A="`)
		require.Contains(t, wire, `"goso.body.base64":"true"`)

		restored, err := stream.MessageUnmarshaller(&wire)
		require.NoError(t, err)
		require.Equal(t, "\xff\x80", restored.Body)
		require.Equal(t, attributes, restored.Attributes)
	}
}

func TestMessageReservesBase64Attribute(t *testing.T) {
	var restored stream.Message
	require.NoError(t, restored.UnmarshalFromString(`{"attributes":{"goso.body.base64":"true","encoding":"application/json"},"body":"aGVsbG8="}`))
	require.Equal(t, "hello", restored.Body)
	require.NotContains(t, restored.Attributes, stream.AttributeBodyBase64)

	wire, err := restored.MarshalToString()
	require.NoError(t, err)
	require.JSONEq(t, `{"attributes":{"encoding":"application/json"},"body":"hello"}`, wire)
}

func TestMessageLegacyBodies(t *testing.T) {
	for _, body := range []string{`{"foo":"bar"}`, `[1,2]`, `"text"`, "42", "true", "null", "aGVsbG8=", "H4sIAAAAAAAA/", ""} {
		t.Run(body, func(t *testing.T) {
			wire, err := json.Marshal(map[string]any{"attributes": map[string]string{"encoding": "application/json"}, "body": body})
			require.NoError(t, err)
			var message stream.Message
			require.NoError(t, message.UnmarshalFromBytes(wire))
			require.Equal(t, body, message.Body)
			require.Equal(t, "application/json", message.Attributes[stream.AttributeEncoding])
		})
	}
}

func TestMessageReadsBase64Bodies(t *testing.T) {
	for _, body := range [][]byte{nil, {}, []byte("hello\x00世界"), {0, 0xff, 0xfe}} {
		wire, err := json.Marshal(map[string]any{
			"attributes": map[string]string{stream.AttributeBodyBase64: "true", "encoding": "application/avro"},
			"body":       body,
		})
		require.NoError(t, err)
		var received stream.Message
		require.NoError(t, received.UnmarshalFromBytes(wire))
		require.Equal(t, string(body), received.Body)
		require.Equal(t, map[string]string{"encoding": "application/avro"}, received.Attributes)
	}
}

func TestMessageMixedAggregateFormats(t *testing.T) {
	var messages []*stream.Message
	require.NoError(t, json.Unmarshal([]byte(`[{"attributes":{},"body":"aGVsbG8="},{"attributes":{"goso.body.base64":"true"},"body":"AP8="}]`), &messages))
	require.Equal(t, "aGVsbG8=", messages[0].Body)
	require.Equal(t, string([]byte{0, 0xff}), messages[1].Body)
	require.NotContains(t, messages[1].Attributes, stream.AttributeBodyBase64)
}

func TestMessageEncodingSurvivesEnvelopeMigration(t *testing.T) {
	for _, compression := range []stream.CompressionType{stream.CompressionNone, stream.CompressionGZip} {
		t.Run(compression.String(), func(t *testing.T) {
			encoder := stream.NewMessageEncoder(&stream.MessageEncoderSettings{
				Encoding:    stream.EncodingJson,
				Compression: compression,
			})
			model := map[string]string{"foo": "bar"}
			message, err := encoder.Encode(t.Context(), model)
			require.NoError(t, err)

			legacy, err := message.MarshalToBytes()
			require.NoError(t, err)
			attributes := maps.Clone(message.Attributes)
			attributes[stream.AttributeBodyBase64] = "true"
			marked, err := json.Marshal(map[string]any{"attributes": attributes, "body": base64.StdEncoding.EncodeToString([]byte(message.Body))})
			require.NoError(t, err)

			for _, wire := range [][]byte{legacy, marked} {
				var received stream.Message
				require.NoError(t, received.UnmarshalFromBytes(wire))
				require.Equal(t, message, &received)
				var restored map[string]string
				_, _, err = encoder.Decode(t.Context(), &received, &restored)
				require.NoError(t, err)
				require.Equal(t, model, restored)
			}
		})
	}
}

func TestMessageUnmarshalPreservesExistingFields(t *testing.T) {
	message := stream.Message{Body: "hello", Attributes: map[string]string{"foo": "bar"}}
	for _, wire := range []string{`{}`, `null`, `{"body":null}`} {
		require.NoError(t, message.UnmarshalFromString(wire))
		require.Equal(t, "hello", message.Body)
		require.Equal(t, map[string]string{"foo": "bar"}, message.Attributes)
	}

	require.Error(t, message.UnmarshalFromString(`{"attributes":{"goso.body.base64":"true"},"body":"invalid!"}`))
	require.Equal(t, "hello", message.Body)
	require.Equal(t, map[string]string{"foo": "bar"}, message.Attributes)

	require.NoError(t, message.UnmarshalFromString(`{"attributes":{"goso.body.base64":"true"},"body":null}`))
	require.Empty(t, message.Body)
	require.NotContains(t, message.Attributes, stream.AttributeBodyBase64)
}
