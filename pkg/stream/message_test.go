package stream_test

import (
	"context"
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
	message := stream.NewMessage("hello", map[string]string{"foo": "bar"})
	wire, err := message.MarshalToString()
	require.NoError(t, err)
	require.JSONEq(t, `{"attributes":{"foo":"bar"},"body":"hello"}`, wire)

	var received stream.Message
	require.NoError(t, received.UnmarshalFromString(wire))
	require.Equal(t, *message, received)

	for _, invalid := range []string{
		`{"attributes":{"number":42},"body":"hello"}`,
		`{"attributes":{"bool":true},"body":"hello"}`,
		`{"attributes":{},"body":42}`,
		`{"attributes":{},"body":true}`,
		`{"attributes":{"goso.body.base64":"true"},"body":"invalid!"}`,
		`{"attributes":{"goso.body.base64":"false"},"body":"hello"}`,
		`{"attributes":{"goso.body.base64":"false"},"body":null}`,
		`{"attributes":{"goso.body.base64":"false"}}`,
	} {
		require.Error(t, received.UnmarshalFromString(invalid))
		require.Equal(t, *message, received)
	}
}

func TestMessageBinaryBodyWireFormat(t *testing.T) {
	message := stream.Message{
		Attributes: map[string]string{stream.AttributeEncoding: stream.EncodingAvro.String()},
		Body:       []byte{0xff, 0x80},
	}
	wire, err := message.MarshalToBytes()
	require.NoError(t, err)
	require.JSONEq(t, `{"attributes":{"encoding":"application/avro","goso.body.base64":"true"},"body":"/4A="}`, string(wire))
	require.Equal(t, []byte{0xff, 0x80}, message.Body)
	require.NotContains(t, message.Attributes, stream.AttributeBodyBase64)

	var restored stream.Message
	require.NoError(t, restored.UnmarshalFromBytes(wire))
	require.Equal(t, message, restored)
}

func TestMessageEscapesCharactersExcludedBySqs(t *testing.T) {
	message := stream.NewMessage("a\ufffe\uffffb", map[string]string{"text": "a\ufffe\uffffb"})
	wire, err := message.MarshalToString()
	require.NoError(t, err)
	require.Contains(t, wire, `"text":"a\ufffe\uffffb"`)
	require.Contains(t, wire, `"body":"a\ufffe\uffffb"`)
	require.NotContains(t, wire, stream.AttributeBodyBase64)

	restored, err := stream.MessageUnmarshaller(&wire)
	require.NoError(t, err)
	require.Equal(t, message, restored)
}

func TestMessageBodyRoundTrip(t *testing.T) {
	for _, attributes := range []map[string]string{nil, {stream.AttributeEncoding: stream.EncodingAvro.String()}} {
		message := stream.Message{Body: []byte("hello\x00世界\xff\xfe"), Attributes: attributes}
		before := maps.Clone(attributes)

		for range 2 {
			wire, err := message.MarshalToBytes()
			require.NoError(t, err)
			var envelope stream.Message
			require.NoError(t, json.Unmarshal(wire, &envelope))
			require.Equal(t, message.Body, envelope.Body)
			require.Len(t, envelope.Attributes, len(attributes))

			for key, value := range attributes {
				require.Equal(t, value, envelope.Attributes[key])
			}

			require.Equal(t, before, message.Attributes)

			var restored stream.Message
			require.NoError(t, restored.UnmarshalFromBytes(wire))
			require.Equal(t, envelope, restored)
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
		require.Equal(t, []byte{0xff, 0x80}, restored.Body)
		require.Equal(t, attributes, restored.Attributes)
	}
}

func TestMessageReservesBase64Attribute(t *testing.T) {
	var restored stream.Message
	require.NoError(t, restored.UnmarshalFromString(`{"attributes":{"goso.body.base64":"true","encoding":"application/json"},"body":"aGVsbG8="}`))
	require.Equal(t, []byte("hello"), restored.Body)
	require.NotContains(t, restored.Attributes, stream.AttributeBodyBase64)

	wire, err := restored.MarshalToString()
	require.NoError(t, err)
	require.JSONEq(t, `{"attributes":{"encoding":"application/json"},"body":"hello"}`, wire)
	require.NotContains(t, restored.Attributes, stream.AttributeBodyBase64)
}

func TestMessageLegacyBodies(t *testing.T) {
	for _, body := range []string{`{"foo":"bar"}`, `[1,2]`, `"text"`, "42", "true", "null", "aGVsbG8=", "H4sIAAAAAAAA/", ""} {
		t.Run(body, func(t *testing.T) {
			wire, err := json.Marshal(map[string]any{"attributes": map[string]string{"encoding": "application/json"}, "body": body})
			require.NoError(t, err)
			var message stream.Message
			require.NoError(t, message.UnmarshalFromBytes(wire))
			require.Equal(t, []byte(body), message.Body)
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
		require.Equal(t, body, received.Body)
		require.Equal(t, map[string]string{"encoding": "application/avro"}, received.Attributes)
	}
}

func TestMessageMixedAggregateFormats(t *testing.T) {
	var messages []*stream.Message
	require.NoError(t, json.Unmarshal([]byte(`[{"attributes":{},"body":"aGVsbG8="},{"attributes":{"goso.body.base64":"true"},"body":"AP8="}]`), &messages))
	require.Equal(t, []byte("aGVsbG8="), messages[0].Body)
	require.Equal(t, []byte{0, 0xff}, messages[1].Body)
	require.NotContains(t, messages[1].Attributes, stream.AttributeBodyBase64)
}

func TestMessageGzipBodyIsNotEncodedTwice(t *testing.T) {
	encoder := stream.NewMessageEncoder(&stream.MessageEncoderSettings{
		Encoding:    stream.EncodingJson,
		Compression: stream.CompressionGZip,
	})
	model := map[string]string{"foo": "bar"}
	message, err := encoder.Encode(t.Context(), model)
	require.NoError(t, err)

	wire, err := message.MarshalToString()
	require.NoError(t, err)
	require.NotContains(t, wire, stream.AttributeBodyBase64)

	var received stream.Message
	require.NoError(t, received.UnmarshalFromString(wire))
	require.Equal(t, stream.CompressionGZip.String(), received.Attributes[stream.AttributeCompression])

	var restored map[string]string
	_, _, err = encoder.Decode(t.Context(), &received, &restored)
	require.NoError(t, err)
	require.Equal(t, model, restored)
}

func TestMessageUnmarshalClearsMissingAndNullBodies(t *testing.T) {
	for _, wire := range []string{
		`{}`,
		`null`,
		`{"body":null}`,
		`{"attributes":{"goso.body.base64":"true"}}`,
		`{"attributes":{"goso.body.base64":"true"},"body":null}`,
	} {
		message := stream.NewMessage("hello", map[string]string{"foo": "bar"})
		require.NoError(t, message.UnmarshalFromString(wire))
		require.Nil(t, message.Body)
		require.Equal(t, map[string]string{"foo": "bar"}, message.Attributes)
	}
}

func TestMessageNilAndEmptyBodies(t *testing.T) {
	for _, body := range [][]byte{nil, {}} {
		message := stream.Message{Body: body, Attributes: map[string]string{}}
		wire, err := message.MarshalToBytes()
		require.NoError(t, err)
		var restored stream.Message
		require.NoError(t, restored.UnmarshalFromBytes(wire))
		require.Equal(t, message, restored)
	}
}
