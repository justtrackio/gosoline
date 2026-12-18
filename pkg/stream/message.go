package stream

import (
	"bytes"
	"fmt"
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
	Attributes map[string]string `json:"attributes"`
	Body       string            `json:"body"`
}

// messageEnvelope has the same fields as Message without its JSON methods.
type messageEnvelope Message

func (m *Message) GetAttributes() map[string]string {
	return m.Attributes
}

// MarshalJSON preserves pre-encoded bodies and encodes raw binary bodies without changing the message.
func (m Message) MarshalJSON() ([]byte, error) {
	if m.Attributes[AttributeBodyBase64] != "true" && !utf8.ValidString(m.Body) {
		m.Body = base64.EncodeToString([]byte(m.Body))
		m.Attributes = funk.MergeMaps(m.Attributes, map[string]string{
			AttributeBodyBase64: strconv.FormatBool(true),
		})
	}

	data, err := json.Marshal(messageEnvelope(m))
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
	var msg messageEnvelope
	if err := json.Unmarshal(data, &msg); err != nil {
		return err
	}

	if msg.Attributes[AttributeBodyBase64] == "true" {
		body, err := base64.DecodeString(msg.Body)
		if err != nil {
			return fmt.Errorf("decode base64 message body: %w", err)
		}

		msg.Body = string(body)
		delete(msg.Attributes, AttributeBodyBase64)
	}

	*m = Message(msg)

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
