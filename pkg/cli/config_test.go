package cli

import (
	"context"
	"testing"
	"time"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnmarshalFlagsIsolation(t *testing.T) {
	t.Setenv("CLI_FLAGS_EXECUTE", "true")
	t.Setenv("CLI_FLAGS_CONFIRM", "from-env")
	t.Setenv("CLI_FLAGS_BUSINESS_UNIT_ID", "99")
	t.Setenv("EXECUTE", "true")
	t.Setenv("CONFIRM", "from-env")
	type settings struct {
		Execute        bool          `cfg:"execute"`
		Confirm        string        `cfg:"confirm" default:"from-struct" validate:"required_if=Execute true"`
		BusinessUnitID uint64        `cfg:"business_unit_id"`
		Timeout        time.Duration `cfg:"timeout"`
		Labels         []string      `cfg:"labels"`
	}
	config := cfg.New()
	require.NoError(t, config.Option(cfg.WithConfigBytes([]byte("cli:\n  flags:\n    execute: true\n    confirm: from-file\n"), "yml")))
	fromConfig, err := config.GetString("cli.flags.confirm")
	require.NoError(t, err)
	assert.NotEmpty(t, fromConfig)

	router := NewRouter(nil).Cmd(Cmd{
		Name: "run",
		Flags: []Flag{
			{Long: "execute", Kind: FlagKindBool},
			{Long: "confirm"},
			{Long: "business-unit-id", Kind: FlagKindUint},
			{Long: "timeout", Kind: FlagKindDuration, Default: "2s"},
			{Long: "labels", Short: "l", Kind: FlagKindList},
		},
	})
	bind := func(args ...string) (*settings, error) {
		input, parseErr := NewInputWithRouter(append([]string{"run"}, args...), router)
		require.NoError(t, parseErr)
		bp, blueprintErr := NewBlueprint(router, input)
		require.NoError(t, blueprintErr)

		return UnmarshalFlags[settings](bp.flagsContext(context.Background()))
	}
	value, err := bind()
	require.NoError(t, err)
	assert.False(t, value.Execute)
	assert.Empty(t, value.Confirm)
	assert.Equal(t, 2*time.Second, value.Timeout)

	_, err = bind("--execute")
	require.ErrorContains(t, err, "required_if")
	value, err = bind("--execute", "--confirm=true", "--business-unit-id=42", "-l", "one", "--labels=two")
	require.NoError(t, err)
	assert.True(t, value.Execute)
	assert.Equal(t, "true", value.Confirm)
	assert.Equal(t, uint64(42), value.BusinessUnitID)
	assert.Equal(t, []string{"one", "two"}, value.Labels)
	value, err = bind("--execute=false", "--confirm=")
	require.NoError(t, err)
	assert.False(t, value.Execute)
	assert.Empty(t, value.Confirm)
	_, err = UnmarshalFlags[settings](context.Background())
	require.ErrorContains(t, err, "not available")

	type authorization struct {
		BusinessUnitID uint64 `cfg:"business_unit_id" validate:"required"`
	}
	input, err := NewInputWithRouter([]string{"run"}, router)
	require.NoError(t, err)
	bp, err := NewBlueprint(router, input)
	require.NoError(t, err)
	_, err = UnmarshalFlags[authorization](bp.flagsContext(context.Background()))
	require.ErrorContains(t, err, "required")
}
