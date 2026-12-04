package consumer

import (
	"fmt"
	"math"
	"time"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/exec"
	"github.com/justtrackio/gosoline/pkg/stream/health"
	"github.com/twmb/franz-go/pkg/kgo"
)

type (
	Balancer            string
	FetchIsolationLevel string
	GroupType           string
	ProcessingMode      string
	StartOffset         string
)

const (
	FirstOffset StartOffset = "first"
	LastOffset  StartOffset = "last"

	ReadCommitted   FetchIsolationLevel = "read_committed"
	ReadUncommitted FetchIsolationLevel = "read_uncommitted"

	CooperativeSticky  Balancer = "cooperative-sticky"
	Sticky             Balancer = "sticky"
	RoundRobinBalancer Balancer = "round-robin"
	Range              Balancer = "range"

	ProcessingModeUnordered ProcessingMode = "unordered"
	ProcessingModeOrdered   ProcessingMode = "ordered"

	// GroupTypeClassic joins a consumer group with the classic protocol, where the group leader assigns partitions.
	GroupTypeClassic GroupType = "classic"
	// GroupTypeConsumer joins a consumer group with the KIP-848 protocol, where the broker assigns partitions.
	GroupTypeConsumer GroupType = "consumer"
	// GroupTypeShare joins a KIP-932 share group, where many members consume the same partition and acknowledge every
	// record on its own.
	GroupTypeShare GroupType = "share"
)

type Settings struct {
	cfg.ResourceIdentifier
	Connection string `cfg:"connection" default:"default"`

	TopicId string `cfg:"topic_id" validate:"required"`
	// GroupId is an optional identifier that can be used as part of the consumer group naming pattern
	GroupId string `cfg:"group_id"`
	// GroupType selects how the consumer joins its group, named after the group types Kafka reports:
	//
	//   - classic (default): a consumer group with the classic rebalance protocol.
	//   - consumer: a consumer group with the KIP-848 protocol (Kafka 4.0+, 4.3+ recommended by franz-go). The broker
	//     assigns partitions and owns session_timeout and heartbeat_interval; the first balancer has to be
	//     cooperative-sticky, sticky or range. On a broker without KIP-848 support franz-go falls back to classic.
	//   - share: a KIP-932 share group (Kafka 4.2+ with share groups enabled). Every record is acknowledged on its own
	//     and many consumers can read the same partition, so records are processed without any ordering.
	GroupType GroupType `cfg:"group_type" default:"classic" validate:"oneof=classic consumer share"`

	StartOffset         StartOffset         `cfg:"start_offset"          default:"last"               validate:"oneof=first last"`
	FetchIsolationLevel FetchIsolationLevel `cfg:"fetch_isolation_level" default:"read_uncommitted"   validate:"oneof=read_committed read_uncommitted"`
	Balancers           []Balancer          `cfg:"balancers"             default:"cooperative-sticky" validate:"dive,oneof=cooperative-sticky sticky round-robin range"`

	// MaxPollRecords should not be too large as exceeding the RebalanceTimeout while still processing records
	// will get the consumer kicked out of the group and lead to duplicate message processing
	MaxPollRecords    int           `cfg:"max_poll_records"   default:"100"`
	RebalanceTimeout  time.Duration `cfg:"rebalance_timeout"  default:"60s"`
	SessionTimeout    time.Duration `cfg:"session_timeout"    default:"45s"`
	HeartbeatInterval time.Duration `cfg:"heartbeat_interval" default:"3s"`
	IdleWaitTime      time.Duration `cfg:"idle_wait_time"     default:"500ms"`
	// ConsumeDelay holds every record back until it is at least this old, measured against the record's kafka
	// timestamp. Disabled by default.
	//
	// The wait happens between polling and processing a record, which also blocks rebalances because the reader
	// runs with kgo.BlockRebalanceOnPoll. Exceeding RebalanceTimeout while a rebalance is pending gets the
	// consumer kicked out of the group and leads to duplicate message processing, so the delay has to stay below
	// it. Raise rebalance_timeout if you need a longer delay.
	//
	// The record timestamp is not necessarily assigned by the broker: with the default topic setting
	// message.timestamp.type=CreateTime it comes from the producer's clock. A record whose timestamp lies in the
	// future is therefore delayed by at most ConsumeDelay, and a record without a timestamp is not delayed at all.
	ConsumeDelay time.Duration `cfg:"consume_delay" default:"0" validate:"min=0,ltfield=RebalanceTimeout"`
	// RedeliveryBackoff pauses the whole share group consumer after any failed delivery.
	// The pause starts at this value and doubles with each further delivery.
	// Failed records stay locked to this consumer from their failure until the rest of the batch and the pause are
	// done, so other members cannot take them.
	// Zero disables the pause.
	RedeliveryBackoff time.Duration `cfg:"redelivery_backoff" default:"1s"`
	// RedeliveryBackoffMax caps the pause, which uses the highest failed delivery count in the batch.
	// Keep the cap plus processing and acknowledgement time below the group's share.record.lock.duration.ms
	// (broker default group.share.record.lock.duration.ms, 30s). Lock expiry acts like a release. The broker archives failed records at group.share.delivery.count.limit.
	RedeliveryBackoffMax time.Duration `cfg:"redelivery_backoff_max" default:"10s"`
	// GraceTime bounds committing the offsets of an already processed batch. The commit gets this much time after
	// processing finished, so offsets still reach the broker when the consumer is shutting down.
	//
	// It does not bound processing itself: the deadline for in flight callbacks belongs to whoever owns them and is
	// passed in via exec.WithDrainContext. Under a stream consumer that is stream.consumer.<name>.grace_time; a
	// caller passing no drain context keeps full control and has its cancellation propagated immediately.
	GraceTime      time.Duration  `cfg:"grace_time"     default:"10s"`
	RunnerCount    int            `cfg:"runner_count"   default:"1" validate:"min=1"`
	ProcessingMode ProcessingMode `cfg:"processing_mode" default:"unordered" validate:"oneof=unordered ordered"`

	Healthcheck health.HealthCheckSettings `cfg:"healthcheck"`
	Backoff     exec.BackoffSettings       `cfg:"backoff"`
}

func (s *Settings) GetStartOffset() kgo.Offset {
	startOffset := kgo.NewOffset().AtStart()
	if s.StartOffset == LastOffset {
		startOffset = kgo.NewOffset().AtEnd()
	}

	return startOffset
}

func (s *Settings) GetFetchIsolationLevel() kgo.IsolationLevel {
	if s.FetchIsolationLevel == ReadCommitted {
		return kgo.ReadCommitted()
	}

	return kgo.ReadUncommitted()
}

func (s *Settings) GetBalancers() []kgo.GroupBalancer {
	var balancers []kgo.GroupBalancer
	for _, b := range s.Balancers {
		switch b {
		case CooperativeSticky:
			balancers = append(balancers, kgo.CooperativeStickyBalancer())
		case Sticky:
			balancers = append(balancers, kgo.StickyBalancer())
		case RoundRobinBalancer:
			balancers = append(balancers, kgo.RoundRobinBalancer())
		case Range:
			balancers = append(balancers, kgo.RangeBalancer())
		}
	}

	return balancers
}

// validateGroupType rejects settings which the configured group type can not honour. The tag based validation can not
// express these rules, as they combine several fields.
func (s *Settings) validateGroupType() error {
	switch s.GroupType {
	case "", GroupTypeClassic:
	case GroupTypeConsumer:
		// franz-go silently falls back to the classic protocol if the first balancer has no server side counterpart.
		if len(s.Balancers) > 0 && s.Balancers[0] == RoundRobinBalancer {
			return fmt.Errorf("group_type %s needs cooperative-sticky, sticky or range as first balancer, got %s", s.GroupType, s.Balancers[0])
		}
	case GroupTypeShare:
		// A share group client only fetches while a poll waits, see shareReader.PollRecords.
		// grace_time also bounds the acknowledgement flush after every batch, see shareReader.CommitRecords.
		if s.IdleWaitTime <= 0 || s.GraceTime <= 0 {
			return fmt.Errorf("group_type %s needs a positive idle_wait_time and grace_time", s.GroupType)
		}

		// franz-go needs a positive bound for its share fetches, see newShareReader.
		if s.MaxPollRecords < 1 || s.MaxPollRecords > math.MaxInt32 {
			return fmt.Errorf("group_type %s needs max_poll_records between 1 and %d, got %d", s.GroupType, math.MaxInt32, s.MaxPollRecords)
		}

		if s.ProcessingMode == ProcessingModeOrdered {
			return fmt.Errorf("group_type %s can not process records in order, use processing_mode %s", s.GroupType, ProcessingModeUnordered)
		}

		// The delay holds records which the share group already locked for this consumer, so a delay close to the
		// record lock duration would hand them to another consumer while they are still waiting here.
		if s.ConsumeDelay > 0 {
			return fmt.Errorf("group_type %s does not support consume_delay", s.GroupType)
		}

		if s.RedeliveryBackoff < 0 || s.RedeliveryBackoffMax < s.RedeliveryBackoff {
			return fmt.Errorf("group_type %s needs 0 <= redelivery_backoff <= redelivery_backoff_max, got %v and %v", s.GroupType, s.RedeliveryBackoff, s.RedeliveryBackoffMax)
		}
	default:
		return fmt.Errorf("unknown group_type %q", s.GroupType)
	}

	return nil
}
