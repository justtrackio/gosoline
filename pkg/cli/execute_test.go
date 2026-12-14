package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/justtrackio/gosoline/pkg/application"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/kernel"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExecute(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.yml")
	second := filepath.Join(dir, "second.yml")
	require.NoError(t, os.WriteFile(first, []byte("ordinary: first\ncli:\n  flags:\n    execute: true\n    confirm: from-file\n"), 0o600))
	require.NoError(t, os.WriteFile(second, []byte("ordinary: second\n"), 0o600))
	t.Setenv("CLI_FLAGS_EXECUTE", "true")
	t.Setenv("CLI_FLAGS_CONFIRM", "from-env")

	cases := []struct {
		name    string
		args    []string
		want    string
		wantErr string
		start   bool
	}{
		{"files", []string{"plain", "--config", first, "-c", second}, `execute=false confirm="" ordinary=second`, "", true},
		{"explicit", []string{"plain", "-c", first, "--"}, `execute=false confirm="" ordinary=first`, "", true},
		{"config after separator", []string{"plain", "--", "--config", filepath.Join(dir, "absent.yml")}, `execute=false confirm="" ordinary=default`, "", true},
		{"literal true", []string{"run", "-c", first, "--execute", "--confirm=true"}, `execute=true confirm="true" ordinary=first`, "", true},
		{"explicit false", []string{"run", "-c", first, "--execute=false"}, `execute=false confirm="" ordinary=first`, "", true},
		{"unknown", []string{"run", "--unknown"}, "", "unknown flag", false},
		{"unknown command", []string{"absent"}, "", "unknown command", false},
		{"missing", []string{"run", "--confirm"}, "", "missing value", false},
		{"duplicate", []string{"run", "--execute", "-e"}, "", "repeated scalar", false},
		{"typed", []string{"run", "--count=bad"}, "", "invalid int value", false},
		{"missing config", []string{"plain", "--config"}, "", "missing value", false},
		{"absent config", []string{"plain", "-c", filepath.Join(dir, "absent.yml")}, "", "can not build application", false},
		{"arguments", []string{"run", "unexpected"}, "", "unexpected positional arguments", false},
		{"help", []string{"run", "--help"}, "", "", false},
		{"false help", []string{"run", "--help=false", "-c", first}, `execute=false confirm="" ordinary=first`, "", true},
		{"help command", []string{"help", "run"}, "", "", false},
		{"invalid help command", []string{"help", "absent"}, "", "unknown command", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			started := false
			built := false
			result := ""
			root := NewCli(WithHelp("test", "CLI test"), WithAppOptions(application.WithConfigSetting("ordinary", "default")))
			module := application.WithModuleFactory("main", func(ctx context.Context, config cfg.Config, logger log.Logger) (kernel.Module, error) {
				built = true
				type settings struct {
					Execute bool   `cfg:"execute"`
					Confirm string `cfg:"confirm"`
				}

				var err error
				var flags *settings
				var ordinary string

				if flags, err = UnmarshalFlags[settings](ctx); err != nil {
					return nil, err
				}

				if ordinary, err = config.GetString("ordinary"); err != nil {
					return nil, err
				}

				return kernel.NewModuleFunc(func(ctx context.Context) error {
					started = true
					result = fmt.Sprintf("execute=%t confirm=%q ordinary=%s", flags.Execute, flags.Confirm, ordinary)

					return nil
				}), nil
			})
			root.Cmd(Cmd{
				Name: "run",
				Flags: []Flag{
					{Long: "execute", Short: "e", Kind: FlagKindBool},
					{Long: "confirm"},
					{Long: "count", Kind: FlagKindInt},
				},
				ValidateArgs: func(args []string) error {
					if len(args) > 0 {
						return fmt.Errorf("unexpected positional arguments")
					}

					return nil
				},
				AppOptions: []application.Option{
					module,
				},
			})
			root.Cmd(Cmd{Name: "plain", AppOptions: []application.Option{module}})
			err := root.Execute(context.Background(), tc.args)

			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, tc.start, built)
			assert.Equal(t, tc.start, started)
			assert.Contains(t, result, tc.want)
		})
	}
}

func TestExecuteContextAndRepeatedCalls(t *testing.T) {
	type contextKey struct{}
	ctx := context.WithValue(context.Background(), contextKey{}, "caller")
	calls := 0
	root := NewCli(WithFlag(Flag{Long: "execute", Kind: FlagKindBool}))
	root.Cmd(Cmd{
		Name: "run",
		AppOptions: []application.Option{
			application.WithModuleFactory("main", func(ctx context.Context, config cfg.Config, logger log.Logger) (kernel.Module, error) {
				assert.Equal(t, "caller", ctx.Value(contextKey{}))

				return kernel.NewModuleFunc(func(ctx context.Context) error {
					assert.Equal(t, "caller", ctx.Value(contextKey{}))

					flags, err := UnmarshalFlags[struct {
						Execute bool `cfg:"execute"`
					}](ctx)
					if err != nil {
						return err
					}

					assert.Equal(t, calls == 0, flags.Execute)
					calls++

					return nil
				}), nil
			}),
		},
	})
	require.NoError(t, root.Execute(ctx, []string{"run", "--execute"}))
	require.NoError(t, root.Execute(ctx, []string{"run"}))
	assert.Equal(t, 2, calls)
	assert.Len(t, root.flags, 2)

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, root.Execute(canceled, []string{"run"}), context.Canceled)
	assert.Equal(t, 2, calls)
}

func TestExecuteApplicationErrors(t *testing.T) {
	factoryErr := errors.New("factory failed")
	root := NewCli()
	root.Cmd(Cmd{
		Name: "run",
		AppOptions: []application.Option{
			application.WithModuleFactory("main", func(ctx context.Context, config cfg.Config, logger log.Logger) (kernel.Module, error) {
				return nil, factoryErr
			}),
		},
	})
	require.ErrorIs(t, root.Execute(context.Background(), []string{"run"}), factoryErr)

	root = NewCli()
	root.Cmd(Cmd{Name: "empty"})
	require.ErrorIs(t, root.Execute(context.Background(), []string{"empty"}), kernel.ErrNoModulesToRun)

	root = NewCli()
	root.Cmd(Cmd{
		Name: "run",
		AppOptions: []application.Option{
			application.WithModuleFactory("main", func(ctx context.Context, config cfg.Config, logger log.Logger) (kernel.Module, error) {
				return kernel.NewModuleFunc(func(ctx context.Context) error {
					return errors.New("handler failed")
				}), nil
			}),
		},
	})
	err := root.Execute(context.Background(), []string{"run"})
	exitErr := &applicationExitError{}
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, kernel.ExitCodeErr, exitErr.code)
}

func TestExecuteCancellationDuringRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := NewCli()
	root.Cmd(Cmd{
		Name: "run",
		AppOptions: []application.Option{
			application.WithModuleFactory("main", func(ctx context.Context, config cfg.Config, logger log.Logger) (kernel.Module, error) {
				return kernel.NewModuleFunc(func(ctx context.Context) error {
					cancel()
					<-ctx.Done()

					return nil
				}), nil
			}),
		},
	})
	require.ErrorIs(t, root.Execute(ctx, []string{"run"}), context.Canceled)
}
