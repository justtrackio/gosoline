package cli_test

import (
	"testing"
	"time"

	"github.com/justtrackio/gosoline/pkg/cli"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTypedFlags(t *testing.T) {
	cases := []struct {
		kind  cli.FlagKind
		value string
		want  any
	}{
		{cli.FlagKindString, "true", "true"},
		{cli.FlagKindString, "", ""},
		{cli.FlagKindInt, "-012", int64(-12)},
		{cli.FlagKindInt, "9223372036854775807", int64(9223372036854775807)},
		{cli.FlagKindUint, "18446744073709551615", uint64(18446744073709551615)},
		{cli.FlagKindFloat, "-0.25", -0.25},
		{cli.FlagKindDuration, "-1m30s", -90 * time.Second},
	}

	for _, tc := range cases {
		t.Run(string(tc.kind)+tc.value, func(t *testing.T) {
			flag := cli.Flag{Long: "value", Kind: tc.kind}
			router := cli.NewRouter(nil).Cmd(cli.Cmd{Name: "run", Flags: []cli.Flag{flag}})
			args := []string{"run", "--value", tc.value}
			input, err := cli.NewInputWithRouter(args, router)
			require.NoError(t, err)
			bp, err := cli.NewBlueprint(router, input)
			require.NoError(t, err)
			require.Len(t, bp.Flags, 1)
			assert.Equal(t, tc.want, bp.Flags[0].Value)

			flag.Default = tc.value
			router = cli.NewRouter(nil).Cmd(cli.Cmd{Name: "run", Flags: []cli.Flag{flag}})
			input, err = cli.NewInputWithRouter([]string{"run"}, router)
			require.NoError(t, err)
			bp, err = cli.NewBlueprint(router, input)
			require.NoError(t, err)

			if tc.value != "" {
				assert.Equal(t, tc.want, bp.Flags[0].Value)
			}
		})
	}
}

func TestInvalidTypedFlagsAndDefaults(t *testing.T) {
	cases := []struct {
		kind  cli.FlagKind
		value string
	}{
		{cli.FlagKindBool, "wrong"},
		{cli.FlagKindInt, "0x10"},
		{cli.FlagKindInt, "9223372036854775808"},
		{cli.FlagKindUint, "-1"},
		{cli.FlagKindUint, "18446744073709551616"},
		{cli.FlagKindFloat, "NaN"},
		{cli.FlagKindFloat, "Inf"},
		{cli.FlagKindFloat, "1e999"},
		{cli.FlagKindDuration, "1"},
		{cli.FlagKindDuration, "999999999999h"},
	}

	for _, tc := range cases {
		t.Run(string(tc.kind)+tc.value, func(t *testing.T) {
			flag := cli.Flag{Long: "value", Kind: tc.kind}
			_, err := cli.NewInputWithArgs([]string{"--value=" + tc.value}, flag)
			require.ErrorContains(t, err, "value")
			flag.Default = tc.value

			for _, args := range [][]string{nil, {"--"}, {"--value=0"}} {
				_, err = cli.NewInputWithArgs(args, flag)
				require.ErrorContains(t, err, "invalid default")
			}
		})
	}
}

func TestRejectedFlags(t *testing.T) {
	flags := []cli.Flag{
		{Long: "confirm", Short: "c"},
		{Long: "execute", Short: "e", Kind: cli.FlagKindBool},
	}

	cases := []struct {
		args []string
		err  string
	}{
		{[]string{"--unknown"}, "unknown flag"},
		{[]string{"--confirm"}, "missing value"},
		{[]string{"--confirm", "--execute"}, "missing value"},
		{[]string{"--confirm", "--"}, "missing value"},
		{[]string{"--confirm=true", "-c", "yes"}, "repeated scalar"},
		{[]string{"--execute", "-e=false"}, "repeated scalar"},
		{[]string{"-ec"}, "requires a value"},
	}

	for _, tc := range cases {
		_, err := cli.NewInputWithArgs(tc.args, flags...)
		require.ErrorContains(t, err, tc.err)
	}

	input, err := cli.NewInputWithArgs([]string{"--confirm=true", "--execute=false"}, flags...)
	require.NoError(t, err)
	assert.Equal(t, "true", input.Flags[0].Value)
}

func TestFlagsDoNotLeakAcrossScopes(t *testing.T) {
	router := cli.NewRouter(nil)
	router.Cmd(cli.Cmd{Name: "other", Flags: []cli.Flag{{Long: "other"}}})
	group := router.Group(cli.Group{Name: "group", Flags: []cli.Flag{{Long: "group", Kind: cli.FlagKindBool}}})
	group.Cmd(cli.Cmd{Name: "run", Flags: []cli.Flag{{Long: "count", Kind: cli.FlagKindInt}}})

	cases := [][]string{
		{"group", "run", "--other=x"},
		{"other", "--group"},
		{"group", "run", "--count=bad"},
		{"group", "run", "--count"},
	}

	for _, args := range cases {
		_, err := cli.NewInputWithRouter(args, router)
		require.Error(t, err)
	}

	_, err := cli.NewInputWithRouter([]string{"--group", "group", "run", "--count", "-2"}, router)
	require.NoError(t, err)
}
