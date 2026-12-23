package stream_test

import (
	"context"
	"testing"
	"time"

	"github.com/justtrackio/gosoline/pkg/clock"
	"github.com/justtrackio/gosoline/pkg/encoding/json"
	"github.com/justtrackio/gosoline/pkg/exec"
	"github.com/justtrackio/gosoline/pkg/kernel"
	"github.com/justtrackio/gosoline/pkg/log"
	logMocks "github.com/justtrackio/gosoline/pkg/log/mocks"
	metricMocks "github.com/justtrackio/gosoline/pkg/metric/mocks"
	"github.com/justtrackio/gosoline/pkg/stream"
	streamMocks "github.com/justtrackio/gosoline/pkg/stream/mocks"
	"github.com/justtrackio/gosoline/pkg/test/matcher"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type ProducerDaemonTestSuite struct {
	suite.Suite

	ctx        context.Context
	cancel     context.CancelFunc
	wait       chan error
	aggregator stream.ProducerDaemonAggregator
	output     *streamMocks.Output
	clock      clock.FakeClock
	executor   exec.Executor
	daemon     producerDaemon
}

type producerDaemon interface {
	stream.Output
	kernel.Module
}

func (s *ProducerDaemonTestSuite) SetupTest() {
	s.ctx, s.cancel = context.WithCancel(s.T().Context())
	s.wait = make(chan error)
}

func (s *ProducerDaemonTestSuite) SetupDaemon(maxLogLevel int, batchSize int, aggregationSize int, interval time.Duration) {
	logger := logMocks.NewLoggerMock(logMocks.WithMockUntilLevel(maxLogLevel))
	metric := metricMocks.NewWriter(s.T())
	metric.EXPECT().WriteOne(matcher.Context, mock.Anything).Return().Maybe()

	s.output = streamMocks.NewOutput(s.T())
	s.clock = clock.NewFakeClock()
	s.executor = exec.NewBackoffExecutor(logger, &exec.ExecutableResource{
		Type: "test",
		Name: "test-output",
	}, &exec.BackoffSettings{
		CancelDelay:     time.Millisecond * 100,
		InitialInterval: time.Millisecond * 50,
		MaxInterval:     time.Second * 3,
	}, []exec.ErrorChecker{exec.CheckRequestCanceled})

	settings := stream.ProducerDaemonSettings{
		Enabled:         true,
		Interval:        interval,
		BufferSize:      1,
		RunnerCount:     1,
		BatchSize:       batchSize,
		AggregationSize: aggregationSize,
	}

	var err error
	s.aggregator, err = stream.NewProducerDaemonAggregator(settings, stream.CompressionNone)
	s.NoError(err)

	s.daemon = stream.NewProducerDaemonWithInterfaces(
		logger,
		metric,
		s.aggregator,
		stream.NewProducerDaemonBatcher(settings),
		s.output,
		s.clock,
		"testDaemon",
		settings,
		true,
	)

	running := make(chan struct{})

	go func() {
		close(running)
		err := s.daemon.Run(s.ctx)
		s.wait <- err
	}()

	<-running
}

func (s *ProducerDaemonTestSuite) stop() error {
	s.cancel()
	err := <-s.wait

	return err
}

func (s *ProducerDaemonTestSuite) expectMessage(messages []stream.WritableMessage) {
	expectedJson, err := json.Marshal(messages)
	s.NoError(err)

	call := s.output.EXPECT().Write(matcher.Context, mock.AnythingOfType("[]stream.WritableMessage"))
	call.Run(func(ctx context.Context, writtenMsg []stream.WritableMessage) {
		writtenJson, err := json.Marshal(writtenMsg)
		s.NoError(err)

		s.JSONEq(string(expectedJson), string(writtenJson))

		// simulate an executor like the real output would use
		_, err = s.executor.Execute(ctx, func(ctx context.Context) (any, error) {
			// return a context canceled error should the context already have been canceled (as the real output would)
			select {
			case <-ctx.Done():
				return nil, context.Canceled
			default:
				return nil, nil
			}
		})

		call.Return(err)
	}).Once()
}

func (s *ProducerDaemonTestSuite) TestRun() {
	s.SetupDaemon(log.PriorityInfo, 1, 1, time.Hour)
	err := s.stop()

	s.NoError(err, "there should be no error on run")
}

func (s *ProducerDaemonTestSuite) TestWriteBatch() {
	s.SetupDaemon(log.PriorityInfo, 2, 1, time.Hour)

	messages := []stream.WritableMessage{
		&stream.Message{Body: []byte("1")},
		&stream.Message{Body: []byte("2")},
		&stream.Message{Body: []byte("3")},
	}

	expected1 := []stream.WritableMessage{
		&stream.Message{Body: []byte("1")},
		&stream.Message{Body: []byte("2")},
	}
	expected2 := []stream.WritableMessage{
		&stream.Message{Body: []byte("3")},
	}
	s.expectMessage(expected1)
	s.expectMessage(expected2)

	err := s.daemon.Write(s.T().Context(), messages)
	s.NoError(err, "there should be no error on write")

	err = s.stop()

	s.NoError(err, "there should be no error on run")
}

func (s *ProducerDaemonTestSuite) TestWriteBatchOnClose() {
	s.SetupDaemon(log.PriorityInfo, 3, 1, time.Hour)

	messages := []stream.WritableMessage{
		&stream.Message{Body: []byte("1")},
		&stream.Message{Body: []byte("2")},
	}

	err := s.daemon.Write(s.T().Context(), messages)
	s.NoError(err, "there should be no error on write")

	expected1 := []stream.WritableMessage{
		&stream.Message{Body: []byte("1")},
		&stream.Message{Body: []byte("2")},
	}
	s.expectMessage(expected1)

	err = s.stop()

	s.NoError(err, "there should be no error on run")
}

func (s *ProducerDaemonTestSuite) TestWriteBatchOnTick() {
	s.SetupDaemon(log.PriorityInfo, 3, 1, time.Hour)

	messages := []stream.WritableMessage{
		&stream.Message{Body: []byte("1")},
		&stream.Message{Body: []byte("2")},
	}

	err := s.daemon.Write(s.T().Context(), messages)
	s.NoError(err, "there should be no error on write")

	expected1 := []stream.WritableMessage{
		&stream.Message{Body: []byte("1")},
		&stream.Message{Body: []byte("2")},
	}
	s.expectMessage(expected1)

	s.clock.Advance(time.Hour)

	err = s.stop()

	s.NoError(err, "there should be no error on run")
}

func (s *ProducerDaemonTestSuite) TestWriteBatchOnTickAfterWrite() {
	s.SetupDaemon(log.PriorityInfo, 2, 1, time.Hour)

	messages := []stream.WritableMessage{
		&stream.Message{Body: []byte("1")},
		&stream.Message{Body: []byte("2")},
		&stream.Message{Body: []byte("3")},
	}

	expected1 := []stream.WritableMessage{
		&stream.Message{Body: []byte("1")},
		&stream.Message{Body: []byte("2")},
	}
	s.expectMessage(expected1)

	err := s.daemon.Write(s.T().Context(), messages)
	s.NoError(err, "there should be no error on write")

	expected2 := []stream.WritableMessage{
		&stream.Message{Body: []byte("3")},
	}
	s.expectMessage(expected2)

	s.clock.Advance(time.Hour)
	time.Sleep(time.Millisecond)
	err = s.stop()

	s.NoError(err, "there should be no error on run")
}

func (s *ProducerDaemonTestSuite) TestWriteAggregate() {
	s.SetupDaemon(log.PriorityInfo, 2, 3, time.Hour)

	messages := []stream.WritableMessage{
		&stream.Message{Body: []byte("1")},
		&stream.Message{Body: []byte("2")},
		&stream.Message{Body: []byte("3")},
	}

	aggregateMessage, err := stream.MarshalJsonMessage(messages, map[string]string{
		stream.AttributeAggregate:      "true",
		stream.AttributeAggregateCount: "3",
	})
	s.NoError(err)

	expected := []stream.WritableMessage{aggregateMessage}
	s.expectMessage(expected)

	err = s.daemon.Write(s.T().Context(), messages)
	s.NoError(err, "there should be no error on write")

	err = s.stop()

	s.NoError(err, "there should be no error on run")
}

func (s *ProducerDaemonTestSuite) TestWriteAfterClose() {
	s.SetupDaemon(log.PriorityWarn, 1, 2, time.Hour)

	messages := []stream.WritableMessage{
		&stream.Message{Body: []byte("1")},
		&stream.Message{Body: []byte("2")},
	}

	err := s.stop()
	s.NoError(err)

	err = s.daemon.Write(s.T().Context(), messages)
	s.EqualError(err, "can't write messages as the producer daemon testDaemon is not running")
}

func TestProducerDaemonPreservesKafkaBodies(t *testing.T) {
	t.Run("default aggregation size", func(t *testing.T) {
		testProducerDaemonPreservesKafkaBodies(t, 1)
	})
	t.Run("noop aggregator", func(t *testing.T) {
		testProducerDaemonPreservesKafkaBodies(t, 3)
	})
}

func testProducerDaemonPreservesKafkaBodies(t *testing.T, aggregationSize int) {
	settings := stream.ProducerDaemonSettings{
		AggregationSize: aggregationSize,
		BatchSize:       4,
		BufferSize:      1,
	}
	metric := metricMocks.NewWriter(t)
	metric.EXPECT().WriteOne(matcher.Context, mock.Anything).Return().Maybe()
	batcher := stream.NewProducerDaemonBatcherWithoutJsonEncoding(settings)
	daemon := stream.NewProducerDaemonWithInterfaces(
		logMocks.NewLoggerMock(logMocks.WithMockAll, logMocks.WithTestingT(t)),
		metric,
		stream.NewProducerDaemonNoopAggregator(),
		batcher,
		streamMocks.NewOutput(t),
		clock.NewFakeClock(),
		"kafka",
		settings,
		false,
	)

	body := []byte{0xff, 0x80}
	require.NoError(t, daemon.Write(t.Context(), []stream.WritableMessage{
		&stream.Message{Attributes: map[string]string{stream.AttributeKafkaKey: "key"}, Body: nil},
		&stream.Message{Body: []byte{}},
		&stream.Message{Body: body},
	}))
	body[0] = 0

	records, err := stream.NewKafkaMessages(batcher.Flush())
	require.NoError(t, err)
	require.Len(t, records, 3)
	require.Equal(t, []byte("key"), records[0].Key)
	require.Nil(t, records[0].Value)
	require.Empty(t, records[0].Headers)
	require.Equal(t, []byte{}, records[1].Value)
	require.Equal(t, []byte{0xff, 0x80}, records[2].Value)
}

func TestProducerDaemonTestSuite(t *testing.T) {
	suite.Run(t, new(ProducerDaemonTestSuite))
}
