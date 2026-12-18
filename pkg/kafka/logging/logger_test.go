package logging_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/clock"
	"github.com/justtrackio/gosoline/pkg/kafka/logging"
	"github.com/justtrackio/gosoline/pkg/log"
	logMocks "github.com/justtrackio/gosoline/pkg/log/mocks"
	"github.com/justtrackio/gosoline/pkg/test/matcher"
	"github.com/stretchr/testify/suite"
	"github.com/twmb/franz-go/pkg/kgo"
	"golang.org/x/sys/unix"
)

type LoggerTestSuite struct {
	suite.Suite
	baseLogger *logMocks.Logger
	logger     kgo.Logger
}

func TestLoggerTestSuite(t *testing.T) {
	suite.Run(t, new(LoggerTestSuite))
}

func (s *LoggerTestSuite) SetupTest() {
	s.baseLogger = logMocks.NewLogger(s.T())
	s.baseLogger.EXPECT().WithChannel("franz-go").Return(s.baseLogger).Once()
	s.logger = logging.NewKafkaLogger(context.Background(), s.baseLogger)
}

func (s *LoggerTestSuite) TestError() {
	s.baseLogger.EXPECT().WithFields(log.Fields{}).Return(s.baseLogger).Once()
	s.baseLogger.EXPECT().Error(matcher.Context, "%s", "some error")

	s.logger.Log(kgo.LogLevelError, "some error")
}

func (s *LoggerTestSuite) TestErrorPreservesPercentSigns() {
	buf := &bytes.Buffer{}
	handler := log.NewHandlerIoWriter(cfg.New(map[string]any{}), log.PriorityError, log.FormatterJson, "main", time.RFC3339, buf)
	baseLogger := log.NewLoggerWithInterfaces(clock.NewFakeClock(), []log.Handler{handler})
	logger := logging.NewKafkaLogger(s.T().Context(), baseLogger)
	message := "request 100% failed: %s %w %%"

	logger.Log(kgo.LogLevelError, message)

	var entry struct {
		Message string `json:"message"`
		Err     string `json:"err"`
	}
	s.Require().NoError(json.Unmarshal(buf.Bytes(), &entry))
	s.Equal(message, entry.Message)
	s.Equal(message, entry.Err)
}

func (s *LoggerTestSuite) TestWarn() {
	s.baseLogger.EXPECT().WithFields(log.Fields{}).Return(s.baseLogger).Once()
	s.baseLogger.EXPECT().Warn(matcher.Context, "%s", "some error")

	s.logger.Log(kgo.LogLevelWarn, "some error")
}

func (s *LoggerTestSuite) TestInfo() {
	s.baseLogger.EXPECT().WithFields(log.Fields{}).Return(s.baseLogger).Once()
	s.baseLogger.EXPECT().Info(matcher.Context, "%s", "some error")

	s.logger.Log(kgo.LogLevelInfo, "some error")
}

func (s *LoggerTestSuite) TestDebug() {
	s.baseLogger.EXPECT().WithFields(log.Fields{}).Return(s.baseLogger).Once()
	s.baseLogger.EXPECT().Debug(matcher.Context, "%s", "some error")

	s.logger.Log(kgo.LogLevelDebug, "some error")
}

func (s *LoggerTestSuite) TestFields() {
	s.baseLogger.EXPECT().WithFields(log.Fields{
		"field_1": 1,
		"field_2": "2",
		"field_3": 3.0,
	}).Return(s.baseLogger).Once()
	s.baseLogger.EXPECT().Error(matcher.Context, "%s", "some error")

	s.logger.Log(kgo.LogLevelError, "some error", "field_1", 1, "field_2", "2", "field_3", 3.0)
}

func (s *LoggerTestSuite) TestFields_DropTrailingFieldWithoutValue() {
	s.baseLogger.EXPECT().WithFields(log.Fields{
		"field_1": 1,
		"field_2": "2",
		"field_3": 3.0,
	}).Return(s.baseLogger).Once()
	s.baseLogger.EXPECT().Error(matcher.Context, "%s", "some error")

	s.logger.Log(kgo.LogLevelError, "some error", "field_1", 1, "field_2", "2", "field_3", 3.0, "field_4")
}

func (s *LoggerTestSuite) TestFields_OneKeyNoValue() {
	s.baseLogger.EXPECT().WithFields(log.Fields{}).Return(s.baseLogger).Once()
	s.baseLogger.EXPECT().Error(matcher.Context, "%s", "some error")

	s.logger.Log(kgo.LogLevelError, "some error", "field_1")
}

func (s *LoggerTestSuite) TestLogGroupManageLoopErrorAsWarning() {
	connRefusedErr := &net.OpError{Op: "dial", Err: unix.ECONNREFUSED}

	s.baseLogger.EXPECT().WithFields(log.Fields{
		"err": connRefusedErr,
	}).Return(s.baseLogger).Once()
	s.baseLogger.EXPECT().Warn(matcher.Context, "%s", logging.KgoGroupManageLoopError)

	s.logger.Log(kgo.LogLevelError, logging.KgoGroupManageLoopError, "err", connRefusedErr)
}
