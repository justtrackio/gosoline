# Stream Package Agent Guide

## Scope
- Unified streaming abstraction covering consumers, producers, encoders, retry handlers, and health reporting.
- Supports multiple transports (SQS, SNS, Kinesis, Kafka, Redis, files, in-memory) via pluggable inputs/outputs.
- Powers mdlsub, metrics exporters, and application stream modules.

## Key files
- `consumer_base.go` - shared dependencies and methods for callback lifecycle, input lifecycle, shutdown, health, tracing and metrics.
- `consumer.go` - callback interfaces and default metric definitions.
- `consumer_single.go`, `consumer_batch.go` - independent single-record and batch processing built on the internal `consumerBase`.
- `consumer*_module_factory.go`, `producer*.go` - module factories and producer logic.
- `input_*.go`, `output_*.go` - transport-specific adapters.
- `encoding_*.go`, `message*.go` - serialization formats and message helpers.
- `kinsumer_*` - autoscaling components for Kinesis-based consumers.

## Common tasks
- Add new transport: implement matching input/output files following existing patterns, expose settings structs, document config keys.
- Extend encoding: add codec in `encoding_<format>.go`, wire into `EncodingConfig`.
- Tune retry/backoff: update `retry_*.go` and ensure metrics + logging remain accurate.

## Testing
- `go test ./pkg/stream` (covers transports via mocks).
- Transports with external deps may need integration tests under `test/stream` (run with `-tags integration,fixtures`).

## Avro encoding

`NewAvroEncoder(schema)` uses the default `github.com/iskorotkov/avro/v2` codec
through `avro.Marshal` / `avro.Unmarshal`, without a Gosoline-specific configuration.
**There is no application-level map-entry cap. GO-2026-5048 remains unmitigated**
under these defaults: malicious materialized maps can still exhaust memory,
despite the fork no longer matching the original module's vulnerability finding.
Do not treat a clear scanner result as proof this allocation risk is fixed.
Schema definitions are passed through unchanged, with the fork's default tag,
block encoding, string/byte and array allocation settings.

The dependency changes from `github.com/hamba/avro/v2 v2.29.0` to
`github.com/iskorotkov/avro/v2 v2.35.0`, which requires Go 1.26 or newer.
Inherited fixes can affect existing applications: comma-separated struct-tag
options are now parsed correctly; decimals exceeding schema precision or fixed
size now fail encoding; enum compatibility and local-timestamp resolution are
corrected. Empty unions are rejected, and float and double decoding is corrected
on big-endian hosts. Schema caches account for referenced named-type definitions,
and decoding while skipping a recursive field no longer overflows the stack at
codec construction. Malformed lengths/indices and truncated skipped collections
fail earlier, and array allocation checks now accumulate across blocks without
changing the configured default limit. This does not harden all malformed input:
truncated records and incomplete varints can still be accepted. Audit decimal
schemas and tagged structs before upgrading. See the upstream
[v2.30.0](https://github.com/hamba/avro/releases/tag/v2.30.0),
[v2.32.0](https://github.com/iskorotkov/avro/releases/tag/v2.32.0),
[v2.33.0](https://github.com/iskorotkov/avro/releases/tag/v2.33.0),
[v2.33.1](https://github.com/iskorotkov/avro/releases/tag/v2.33.1),
[v2.34.0](https://github.com/iskorotkov/avro/releases/tag/v2.34.0) and
[v2.35.0](https://github.com/iskorotkov/avro/releases/tag/v2.35.0) release notes.

The fork reuses existing map values: decoding nested maps into a reused destination
merges nested entries rather than replacing them. An incoming empty nested map
preserves existing entries, and duplicate wire keys can merge nested map contents.
This nested-map merge behaviour is explicitly accepted for this upgrade. Fresh
decode destinations avoid stale entries between decodes; duplicate wire keys
still merge nested maps even when the destination starts empty.

Global configuration, named-type registrations and type converters continue to
configure stream encoding through the fork's default codec. Consumers that
previously configured Hamba must migrate those imports and registrations to
`github.com/iskorotkov/avro/v2`; the two module paths do not share global state.
No Gosoline-specific registration API is introduced.

### Caller-supplied codec

`NewAvroEncoderWithCodec(schema, codec)` accepts an application-created `avro.API`.
The same codec handles encoding and decoding. Gosoline does not create additional
defaults, change global configuration, or add YAML/environment settings.

For example, an application can read its own settings and pass their values into
this startup function:

```go
func registerAvro(schema string, maxMapEntries, maxValueBytes int) error {
    codec := avro.Config{
        MaxMapAllocSize:  maxMapEntries,
        MaxByteSliceSize: maxValueBytes,
    }.Freeze()

    encoder, err := stream.NewAvroEncoderWithCodec(schema, codec)
    if err != nil {
        return err
    }

    stream.AddMessageBodyEncoder(stream.EncodingAvro, encoder)
    return nil
}
```

Here `avro` is `github.com/iskorotkov/avro/v2` and `stream` is
`github.com/justtrackio/gosoline/pkg/stream`. These parameters are application
policy, not Gosoline defaults. Other upstream `avro.Config` settings can be
supplied in the same way.

For custom union types or logical-type conversions, call `codec.Register` or
`codec.RegisterTypeConverters` on that same instance before using the encoder.
Global registrations do not configure a separately frozen codec. The constructor
retains the supplied instance; it does not clone it or modify its configuration.
A nil codec is rejected.

Register the encoder before starting concurrent stream processing.
`AddMessageBodyEncoder` stores one encoder per encoding type for the process;
another Avro registration replaces the previous one. Direct callers can instead
keep separate encoders with different codecs without registering them globally.

A positive `MaxMapAllocSize` limits incoming entries cumulatively across the
blocks of each materialized map. It does not limit total message memory or
skipped fields, and it does not change the fork's nested-map merge behaviour.
Nonpositive values leave this protection effectively unbounded. Applications
that leave it disabled retain the GO-2026-5048 allocation risk.
`MaxByteSliceSize` separately limits each decoded string/byte value; its upstream
zero-value behaviour is unchanged. Limits apply during decoding, not as a
producer-side payload validation policy. Decode errors propagate through the
existing stream error path; no retry or dead-letter policy is added here.

The existing constructor continues to use the current fork `avro.DefaultConfig`
on each encode/decode call. Applications that do not opt into the new constructor
keep their existing configuration and registration behaviour.


`encoding_test.go` pins the historical wire format and checks truncated huge
skipped map/array blocks, minimum block-count overflow and negative block sizes
in a bounded subprocess. These fixtures omit collections from the destination
and do not materialize huge allocations. Header-only EOF acceptance is inherited
from the previous codec and is not hardened here.

## Transport types
| Input | Output | Config prefix |
|-------|--------|---------------|
| SQS | SQS | `stream.input/output.sqs` |
| SNS | SNS | `stream.input/output.sns` |
| Kinesis | Kinesis | `stream.input/output.kinesis` |
| Kafka | Kafka | `stream.input/output.kafka` |
| Redis | Redis | `stream.input/output.redis` |
| File | File | `stream.input/output.file` |
| InMemory | InMemory | (testing) |

## Config keys

Stream inputs and outputs (SQS, SNS, Kinesis, Kafka) use a `cfg.ResourceIdentifier` embedded directly in their
configuration structs. This means the fields are **flat** — no extra nesting level:

| Field | Config key | Required | Description |
|-------|------------|----------|-------------|
| `application` | `application` | no | Name of the owning application. Defaults to `app.name`. |
| `env` | `env` | no | Environment of the owning application. Defaults to `app.env`. |
| `tags` | `tags` | no | Tags for pattern expansion. Merged with `app.tags`; per-resource keys win. |

**Exception:** Redis list inputs and outputs do **not** use `ResourceIdentifier`. They only require `server_name`, `key`,
and transport-specific settings. Redis naming is handled by the Redis client's own naming configuration
(`redis.<client_name>.naming`).

**Kafka/Kinesis inputs** (`KafkaInputConfiguration`, `KinesisInputConfiguration`) embed their transport
`Settings` struct directly (`kafkaConsumer.Settings`, `kinesis.Settings`), which themselves embed
`cfg.ResourceIdentifier`. The config keys are therefore also flat (`application`, `env`, `tags`).

### Output example (SQS)
```yaml
stream:
  output:
    my-output:
      type: sqs
      application: my-app       # optional, defaults to app.name
      tags:                     # optional, merged with app.tags
        project: my-project
        family: my-family
        group: my-group
      queue_id: my-queue
      client_name: default
```

### Input example (SQS)
```yaml
stream:
  input:
    my-input:
      type: sqs
      application: target-app   # optional, defaults to app.name
      tags:                     # optional
        project: my-project
        family: my-family
        group: my-group
      queue_id: my-queue
```

### SNS input with targets
```yaml
stream:
  input:
    my-sns-input:
      type: sns
      id: my-consumer
      grace_time: 10s          # acknowledgement window after processing drains
      acknowledgement_mode: individual # use batch only when delayed deletion is acceptable
      tags:                     # optional — identity of the SQS queue used for fan-out
        project: my-project
        family: my-family
        group: my-group
      targets:
        - application: target-app   # optional — identity of the SNS topic to subscribe to
          tags:
            project: target-project
            family: target-family
            group: target-group
          topic_id: my-topic
```

### Consumer config
```yaml
stream:
  consumer:
    my-consumer:
      input: sqs
      encoding: json
      retry:
        enabled: true
```

Consumer callback concurrency is defined by the input transport. SQS uses
`stream.input.<name>.runner_count` to control the number of receive loops. Kafka uses the same input setting to bound
concurrent processing across assigned partitions. Its default `processing_mode` is `unordered`, so records from the same
topic-partition may be processed concurrently. Set `processing_mode: ordered` to process records sequentially within each
topic-partition while retaining concurrency across partitions. Kinesis uses the same settings to globally bound record
processing across all shards owned by one kinsumer. In `ordered` mode it processes each shard sequentially while retaining
concurrency across shards; in `unordered` mode records from the same shard may be processed concurrently, but checkpoints
still advance in shard order. In-memory inputs use `runner_count` to control the number of concurrent message-processing
callbacks.

Both single-record and batch consumers require strictly positive `idle_timeout` and
`grace_time` values, enforced when unmarshalling the shared consumer settings.

### Batch consumers

`NewBatchConsumer` / `NewUntypedBatchConsumer` and their multi-factories
provide serial, channel-driven collection using `batch_size` and `idle_timeout`.
The bounded admission channel uses `buffer_size` (default: `batch_size`); inputs
can retain their default single runner. The timer resets on each flush.

Primary transport callbacks acknowledge buffering, before business processing.
Callback results use existing retry handlers (`retry.type: sqs` by default).
Batch consumers construct independent retry queues even for primary transports
with native redelivery, because primary records have already been acknowledged.
Retry callbacks wait for business completion; failures stay unacknowledged for
SQS redelivery/DLQ. Retry envelopes flush promptly so a single runner can progress
without filling a batch. No batch-specific retry scheduler or backlog is needed.

Batch processing uses the shared consumer drain deadline and flushes admitted
records when inputs finish. Failed primary work goes to the retry handler; a
failed final retry write is logged and returns a run error. Metrics, tracing and
health track actual batch work. Aggregate envelopes flatten into children;
primary admission acknowledgement does not depend on `aggregate_message_mode`.
Retry envelopes acknowledge only if all children succeed. One aggregate may
exceed the batch-size threshold. Preserve original propagation
attributes for retries while decoding copies for the callback.
Every admitted record carries an explicit retry payload; flattened primary children
replace it with their individual aggregate envelope instead of using a nil fallback.

Each record is decoded with its own input/envelope context and the shared drain
cancellation. The first successfully decoded record supplies the batch callback's
context; configured sampling is applied to that context, respecting propagated
decisions. Failed aggregate children are retried in individual, uncompressed JSON
aggregate envelopes retaining the original envelope attributes and child overrides.

See `examples/stream/batch-consumer` for a runnable file-input example and all
application runners. Unit tests are in `consumer_batch_test.go`: the testify
`BatchConsumerTestSuite` owns fresh fixtures for each test and subtest, with
explicit consumer startup and cleanup before mock assertions. Factory and
type-erasure tests remain standalone.
The batch suite injects a fake clock for flushing, health and shutdown deadlines;
real-time waits are bounded goroutine/watchdog synchronization only.

Single `Consumer` and `BatchConsumer` both embed an internal `consumerBase`;
batch factories construct the base directly rather than creating a single-record
consumer with a nil callback. Each concrete consumer owns its processing and
acknowledgement/retry policies. The existing batch WithInterfaces constructor
can still reuse an unstarted single consumer's base for dependency injection.
`NewUntypedBatchConsumerWithInterfaces` returns `(*BatchConsumer, error)`;
Batch and buffer sizes are validated through their settings tags during config
unmarshalling. Direct WithInterfaces callers must supply validated settings.
Consumer lifecycle uses internal `init`, `run`, and `inputsFinished` hooks directly on `consumerBase`,
independent of single-record processing. Concrete consumer constructors initialize
the final hooks directly. Batch consumers wire collection and
optional callback background work directly, closing admission after both inputs
finish. Schema configuration is passed separately during encoder construction;
batch callbacks do not need a single-record adapter.

### Delayed consumption

Kafka and Kinesis inputs can hold records back until they reached a minimum age via
`stream.input.<name>.consume_delay` (disabled by default). Each record is delayed individually, so a record already
older than the delay is passed on immediately and a backlog is consumed at full speed. The wait is reported as the
`SleepDuration` metric and is included in `ProcessDuration`. Consumer lag sits at roughly `consume_delay` by design, so
lag alerting has to account for it.

The two transports differ in what the age is measured against:

- Kinesis uses the record's approximate arrival timestamp, which is always assigned by the stream.
- Kafka uses the record's timestamp, which the broker only assigns for topics configured with
  `message.timestamp.type=LogAppendTime`. With the default `CreateTime` it comes from the producer, so it is not
  trustworthy: a record dated into the future is delayed by at most `consume_delay`, and a record without a timestamp is
  not delayed at all.

For Kafka the delay also blocks rebalances, because the reader runs with `kgo.BlockRebalanceOnPoll`. Exceeding
`rebalance_timeout` while a rebalance is pending gets the consumer kicked out of its group and causes duplicate
processing, so `consume_delay` is validated to be strictly below `rebalance_timeout` and the config is rejected
otherwise. Raise `rebalance_timeout` if you need a longer delay. Note that a batch costs roughly
`consume_delay + the timestamp spread within the batch` rather than `max_poll_records × consume_delay`, since records age
while their predecessors are waiting.

A shutdown ends an ongoing wait early. Kafka then still processes the record if it is the first of its work unit,
because that record is committed either way (see the offset gap invariant in `processRecordWorkUnits`); Kinesis leaves
the record for redelivery.

### Kafka group types

`stream.input.<name>.group_type` selects how a Kafka input joins its group. It defaults to `classic`.

| Value | Kafka feature | Delivery |
|-------|---------------|----------|
| `classic` | Consumer group, classic rebalance protocol | Each partition has one consumer; offsets are committed per batch. |
| `consumer` | Consumer group, KIP-848 protocol (Kafka 4.0+) | As `classic`, but the broker assigns partitions, so rebalances do not stop the whole group. |
| `share` | Share group, KIP-932 (Kafka 4.2+ with share groups enabled) | Many consumers read the same partition; every record is acknowledged on its own. |

With `consumer`, the broker owns the session timeout and heartbeat interval (`group.consumer.*` broker configs), so
`session_timeout` and `heartbeat_interval` have no effect, and the first balancer has to be `cooperative-sticky`,
`sticky` or `range`. franz-go recommends Kafka 4.3+ and falls back to the classic protocol on a broker without KIP-848
support. A group can switch between `classic` and `consumer` while it keeps its `group_id` and committed offsets, as
long as the broker's `group.consumer.migration.policy` allows it.

`share` suits a work queue that needs more consumers than the topic has partitions. Each record is locked for the
consumer that fetched it until it is acknowledged:

- The consumer accepts successful records and pauses before releasing failed records. The pause stops the whole
  consumer, and the failed records stay locked to it so other members cannot take them. The pause starts at
  `redelivery_backoff` (default `1s`) and doubles for each delivery after the first, using the highest failed
  delivery count in the batch. The cap is `redelivery_backoff_max` (default `10s`). Set `redelivery_backoff`
  to `0` to disable the pause. The broker archives a record that fails its final allowed delivery under
  `group.share.delivery.count.limit` (default 5); the consumer does not know that limit, so it pauses before that
  release too.
  Records a shutdown kept from being processed are released. Kafka owns these retries, so a single-record consumer
  skips its configured retry handler, as for SQS; drain an existing retry queue before switching an input to `share`.
  Kafka can only redeliver a whole record, so an aggregate is released as a whole if any of its messages fails:
  `aggregate_message_mode` always acts as `atLeastOnce`, and the successful messages run again.
- A batch consumer acknowledges a record once it enters the batch buffer, as with consumer groups. Kafka accepts it at
  that point; a failed batch goes to the batch retry handler, and a crash before the batch ran loses its records.
- Records are processed without any ordering, across and within partitions. `processing_mode: ordered` and
  `consume_delay` are rejected.
- Lock expiry acts like a release, so callbacks must be idempotent. The lock starts when the broker acquires the
  record for the fetch. Keep ⌈`max_poll_records` ÷ `runner_count`⌉ × worst-case callback duration + the acknowledgement
  flush wait (`grace_time`) + `redelivery_backoff_max` well below the group's `share.record.lock.duration.ms` (broker default
  `group.share.record.lock.duration.ms`, 30s).
  The consumer cuts the pause short before the earliest lock deadline among failed records.
  Each fetch locks at most `max_poll_records`
  records to keep records from waiting, locked, in the client buffer, and only runs while a poll waits up to
  `idle_wait_time`.
- Share groups have no transactions or exactly-once delivery, and a share group can not take over the `group_id` of a
  consumer group: pick a new `group_id` when switching an input to `share`.
- The broker decides where a new share group starts reading (group config `share.auto.offset.reset`, default
  `latest`); `start_offset`, `fetch_isolation_level`, the balancers and the rebalance settings do not apply.

### Shutdown draining

There are two kinds of grace time and they belong to different layers:

| Setting | Bounds |
|---------|--------|
| `stream.consumer.<name>.grace_time` | How long a **record** has to be processed. Single authoritative processing deadline for every input, primary and retry alike. |
| `stream.input.<name>.grace_time` | How long the **input** has to commit what was processed: SQS message acknowledgement, Kafka offset commit. Kinesis uses `release_delay` for its equivalent (final checkpoint persist, shard release, client deregistration). |

Once shutdown starts, inputs must stop fetching new messages. SQS and in-memory inputs may still process messages from an
already fetched receive batch or buffer until the consumer's grace deadline expires. Kafka and Kinesis stop admitting
fetched-but-not-yet-callback records immediately; only records already handed to a callback may continue until that
deadline. At that point, in-flight callback contexts are canceled and remaining messages are left for retry, and only
then does the input's own commit window start.

Inputs never run a processing timer of their own. The consumer publishes its drain deadline on the context it passes to
`Input.Run` via `exec.WithDrainContext`, and Kafka and Kinesis keep in-flight handlers alive until it fires. An input
driven by something other than a `stream.Consumer` receives no drain context and propagates cancellation immediately, so
that caller keeps full control over its own shutdown.

Kafka consumer groups and Kinesis both commit every record that was handed to the callback, even when the callback
returned `ack=false`. Redelivery is owned by the consumer retry queue, so running these inputs with `retry.enabled: false`
drops failed records. A Kafka share group releases a failed record instead, see Kafka group types. Kinesis stops admitting records from an already fetched batch as soon as shutdown starts and advances the shard
checkpoint only through the contiguous handled prefix.

SQS inputs acknowledge each successfully processed message individually by default. Set
`stream.input.<name>.acknowledgement_mode: batch` to issue one SQS batch delete for all successfully processed messages
from a receive result. Batch acknowledgement reduces delete requests, but waits for the complete receive batch to finish
processing before deleting any of its messages.

### Retry context propagation

Consumers decode a copy of the message attributes so context decoders can remove propagation attributes from the
callback's view while the original message retains them for retries and redelivery. Preserve this separation for both
single messages and aggregates.

Model selection, nil-model and decoding failures follow the same retry policy as
callback failures. Aggregate panic recovery uses the effective aggregate retry
policy rather than just the primary transport's native-redelivery capability.

`Message` JSON serialization uses the `attributes`/`body` representation.
Attribute values must be strings; numeric and boolean values are rejected
rather than converted. Bodies are serialized directly as JSON strings, without
base64 encoding or special handling of the `goso.body.base64` attribute.
All attributes, including the payload-format `encoding` attribute, are preserved.
Bodies, attribute keys and attribute values are expected to be valid UTF-8 strings;
arbitrary binary bodies are not guaranteed to survive JSON serialization or SQS retries.

## Related packages
- `pkg/cloud/aws/sqs`, `sns`, `kinesis` - AWS transport clients
- `pkg/kafka` - Kafka client integration
- `pkg/mdlsub` - model subscription built on stream

## Tips
- Keep message attributes consistent; mdlsub and metric pipelines rely on canonical headers.
- Use context cancellation carefully—consumers/producers run inside kernel modules.
- Document new module factory names in `examples/stream` so users can discover them quickly.
