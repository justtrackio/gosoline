package stream

import (
	"bytes"
	"fmt"
	"maps"
	"strconv"
	"unicode/utf8"

	"github.com/justtrackio/gosoline/pkg/encoding/base64"
	"github.com/justtrackio/gosoline/pkg/encoding/json"
	"github.com/justtrackio/gosoline/pkg/funk"
)

const (
	// AttributeBodyBase64 marks a Base64-encoded body in a JSON envelope. It is removed on receipt.
	AttributeBodyBase64                 = "goso.body.base64"
	AttributeSqsMessageId               = "sqsMessageId"
	AttributeSqsReceiptHandle           = "sqsReceiptHandle"
	AttributeSqsApproximateReceiveCount = "sqsApproximateReceiveCount"
)

type Message struct {
	Attributes map[string]string
	Body       []byte
}

// messageEnvelope is used to encode and decode messages as JSON.
type messageEnvelope struct {
	Attributes map[string]string `json:"attributes"`
	Body       *string           `json:"body"`
}

func (m *Message) GetAttributes() map[string]string {
	return m.Attributes
}

// MarshalJSON preserves pre-encoded bodies and Base64-encodes non-UTF-8 bodies.
func (m Message) MarshalJSON() ([]byte, error) {
	if m.Attributes[AttributeBodyBase64] != "true" && !utf8.Valid(m.Body) {
		m.Body = base64.Encode(m.Body)
		m.Attributes = funk.MergeMaps(m.Attributes, map[string]string{
			AttributeBodyBase64: strconv.FormatBool(true),
		})
	}

	msg := messageEnvelope{
		Attributes: m.Attributes,
	}

	if m.Body != nil {
		msg.Body = new(string(m.Body))
	}

	data, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}

	// SQS excludes these two code points even though JSON permits them.
	if bytes.Contains(data, []byte("\ufffe")) {
		data = bytes.ReplaceAll(data, []byte("\ufffe"), []byte(`\ufffe`))
	}
	if bytes.Contains(data, []byte("\uffff")) {
		data = bytes.ReplaceAll(data, []byte("\uffff"), []byte(`\uffff`))
	}

	return data, nil
}

// UnmarshalJSON decodes marked bodies and removes the envelope's Base64 marker.
func (m *Message) UnmarshalJSON(data []byte) error {
	// Decode into a copy so a failed decode cannot change the receiver's attributes.
	var msg messageEnvelope
	msg.Attributes = maps.Clone(m.Attributes)
	delete(msg.Attributes, AttributeBodyBase64)

	if err := json.Unmarshal(data, &msg); err != nil {
		return err
	}

	marker, marked := msg.Attributes[AttributeBodyBase64]
	if marked && marker != "true" {
		return fmt.Errorf(`invalid %s marker: expected "true"`, AttributeBodyBase64)
	}
	delete(msg.Attributes, AttributeBodyBase64)

	switch {
	case msg.Body == nil:
		m.Body = nil
	case marked:
		body, err := base64.DecodeString(*msg.Body)
		if err != nil {
			return fmt.Errorf("decode base64 message body: %w", err)
		}

		m.Body = body
	default:
		m.Body = []byte(*msg.Body)
	}
	m.Attributes = msg.Attributes

	return nil
}

func (m *Message) MarshalToBytes() ([]byte, error) {
	return m.MarshalJSON()
}

func (m *Message) MarshalToString() (string, error) {
	data, err := m.MarshalJSON()

	return string(data), err
}

func (m *Message) UnmarshalFromBytes(data []byte) error {
	return m.UnmarshalJSON(data)
}

func (m *Message) UnmarshalFromString(data string) error {
	return m.UnmarshalJSON([]byte(data))
}
