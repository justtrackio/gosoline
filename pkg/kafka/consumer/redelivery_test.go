package consumer

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRedeliveryDelay(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	c := consumer{settings: &Settings{RedeliveryBackoff: 5 * time.Second, RedeliveryBackoffMax: 10 * time.Second}}

	t.Run("cuts the pause short before the lock expires", func(t *testing.T) {
		assert.Equal(t, 3*time.Second, c.redeliveryDelay(2, now, now.Add(5*time.Second)))
	})

	t.Run("skips the pause when only the release margin remains", func(t *testing.T) {
		assert.Zero(t, c.redeliveryDelay(2, now, now.Add(time.Second)))
	})

	t.Run("doubles per delivery up to the maximum", func(t *testing.T) {
		c := consumer{settings: &Settings{RedeliveryBackoff: time.Second, RedeliveryBackoffMax: 3 * time.Second}}
		for deliveryCount, want := range map[int32]time.Duration{1: time.Second, 2: 2 * time.Second, 3: 3 * time.Second, 100: 3 * time.Second} {
			assert.Equal(t, want, c.redeliveryDelay(deliveryCount, now, time.Time{}), "delivery count %d", deliveryCount)
		}
	})
}
