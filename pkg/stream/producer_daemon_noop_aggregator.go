package stream

import "context"

// producerDaemonNoopAggregator creates a single message aggregate
type producerDaemonNoopAggregator struct{}

func NewProducerDaemonNoopAggregator() ProducerDaemonAggregator {
	return &producerDaemonNoopAggregator{}
}

func (a *producerDaemonNoopAggregator) Write(_ context.Context, msg *Message) ([]AggregateFlush, error) {
	return []AggregateFlush{
		{
			Attributes:   msg.Attributes,
			MessageCount: 1,
			Body:         msg.Body,
		},
	}, nil
}

func (a *producerDaemonNoopAggregator) Flush() ([]AggregateFlush, error) {
	// we already flush our single message aggregate on write
	return nil, nil
}
