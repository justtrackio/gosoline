package consumer_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/kafka/consumer"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/reslife"
	"github.com/justtrackio/gosoline/pkg/stream/health"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestConfig() cfg.GosoConf {
	return cfg.New(map[string]any{
		"app": map[string]any{
			"env":  "test",
			"name": "testapp",
		},
		"kafka": map[string]any{
			"naming": map[string]any{
				"group_pattern": "{app.name}-{groupId}",
				"topic_pattern": "{app.name}-{topicId}",
			},
			"connection": map[string]any{
				"default": map[string]any{
					"brokers":     []any{"localhost:9092"},
					"tls_enabled": false,
				},
			},
		},
	})
}

func newTestSettings() consumer.Settings {
	return consumer.Settings{
		Connection:  "default",
		GroupId:     "test-group",
		TopicId:     "test-topic",
		Healthcheck: health.HealthCheckSettings{Timeout: 5 * time.Minute},
	}
}

func TestNewConsumer_RegistersResolvedGroups(t *testing.T) {
	for _, tt := range []struct {
		name     string
		excludes []string
		want     []string
	}{
		{
			name: "different groups on the same topic",
			want: []string{"testapp-first-group", "testapp-second-group"},
		},
		{
			name:     "one group is excluded",
			excludes: []string{"^kafka/testapp-test-topic/consumer/testapp-first-group$"},
			want:     []string{"testapp-second-group"},
		},
		{
			name:     "old exact topic exclusion does not match",
			excludes: []string{"^kafka/testapp-test-topic/consumer$"},
			want:     []string{"testapp-first-group", "testapp-second-group"},
		},
		{
			name:     "topic exclusion applies to all groups",
			excludes: []string{"^kafka/testapp-test-topic/consumer(/|$)"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := appctx.WithContainer(t.Context())
			config := newTestConfig()
			logger := log.NewLogger()
			if len(tt.excludes) > 0 {
				require.NoError(t, config.Option(cfg.WithConfigMap(map[string]any{
					"resource_lifecycles.register.excludes": tt.excludes,
				})))
			}

			for _, entry := range []struct {
				name    string
				groupId string
			}{
				{name: "consumer-a", groupId: "first_group"},
				{name: "consumer-b", groupId: "second_group"},
				{name: "consumer-c", groupId: "first_group"},
			} {
				settings := newTestSettings()
				settings.GroupId = entry.groupId
				_, err := consumer.NewConsumer(ctx, config, logger, &settings, entry.name)
				require.NoError(t, err)
			}

			manager, err := reslife.NewLifeCycleManager(ctx, config, logger)
			require.NoError(t, err)
			require.NoError(t, manager.Register(ctx))

			metadata, err := appctx.ProvideMetadata(ctx)
			require.NoError(t, err)
			body, err := json.Marshal(metadata.Msi())
			require.NoError(t, err)

			var payload struct {
				Kafka struct {
					Consumers []struct {
						GroupId string `json:"group_id"`
						Topic   string `json:"topic"`
					} `json:"consumers"`
				} `json:"kafka"`
			}
			require.NoError(t, json.Unmarshal(body, &payload))
			var groupIds []string
			for _, entry := range payload.Kafka.Consumers {
				require.Equal(t, "testapp-test-topic", entry.Topic)
				groupIds = append(groupIds, entry.GroupId)
			}
			require.ElementsMatch(t, tt.want, groupIds)
		})
	}
}

func TestNewConsumer_FailsWithoutAppContext(t *testing.T) {
	ctx := t.Context()
	config := newTestConfig()

	settings := newTestSettings()
	_, err := consumer.NewConsumer(ctx, config, log.NewLogger(), &settings, "test-consumer")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to add kafka consumer lifecycle manager")
}
