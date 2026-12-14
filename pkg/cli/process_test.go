package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justtrackio/gosoline/pkg/application"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/kernel"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCliProcess(t *testing.T) {
	if os.Getenv("GOSOLINE_CLI_TEST_PROCESS") == "1" {
		os.Args = append(os.Args[:1], os.Args[3:]...)
		root := NewCli(WithHelp("test", "CLI test"), WithAppOptions(application.WithConfigSetting("ordinary", "default")))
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
				application.WithModuleFactory("main", func(ctx context.Context, config cfg.Config, logger log.Logger) (kernel.Module, error) {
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

					fmt.Printf("STARTED execute=%t confirm=%q ordinary=%s\n", flags.Execute, flags.Confirm, ordinary)
					os.Exit(0)

					return nil, nil
				}),
			},
		})
		root.Cmd(Cmd{Name: "plain", AppOptions: root.cmds["run"].AppOptions})
		root.Run()

		return
	}

	dir := t.TempDir()
	first := filepath.Join(dir, "first.yml")
	second := filepath.Join(dir, "second.yml")
	require.NoError(t, os.WriteFile(first, []byte("ordinary: first\ncli:\n  flags:\n    execute: true\n    confirm: from-file\n"), 0o600))
	require.NoError(t, os.WriteFile(second, []byte("ordinary: second\n"), 0o600))
	t.Setenv("CLI_FLAGS_EXECUTE", "true")
	t.Setenv("CLI_FLAGS_CONFIRM", "from-env")

	cases := []struct {
		name  string
		args  []string
		want  string
		fail  bool
		start bool
	}{
		{"files", []string{"plain", "--config", first, "-c", second}, `execute=false confirm="" ordinary=second`, false, true},
		{"explicit", []string{"plain", "-c", first, "--"}, `execute=false confirm="" ordinary=first`, false, true},
		{"config after separator", []string{"plain", "--", "--config", filepath.Join(dir, "absent.yml")}, `execute=false confirm="" ordinary=default`, false, true},
		{"literal true", []string{"run", "-c", first, "--execute", "--confirm=true"}, `execute=true confirm="true" ordinary=first`, false, true},
		{"explicit false", []string{"run", "-c", first, "--execute=false"}, `execute=false confirm="" ordinary=first`, false, true},
		{"unknown", []string{"run", "--unknown"}, "unknown flag", true, false},
		{"missing", []string{"run", "--confirm"}, "missing value", true, false},
		{"duplicate", []string{"run", "--execute", "-e"}, "repeated scalar", true, false},
		{"typed", []string{"run", "--count=bad"}, "invalid int value", true, false},
		{"missing config", []string{"plain", "--config"}, "missing value", true, false},
		{"help", []string{"run", "--help"}, "USAGE", false, false},
		{"false help", []string{"run", "--help=false", "-c", first}, `execute=false confirm="" ordinary=first`, false, true},
		{"help command", []string{"help", "run"}, "USAGE", false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"-test.run=^TestCliProcess$", "--"}, tc.args...)
			cmd := exec.Command(os.Args[0], args...)
			cmd.Env = append(os.Environ(), "GOSOLINE_CLI_TEST_PROCESS=1")
			output, err := cmd.CombinedOutput()

			if tc.fail {
				require.Error(t, err)
			} else {
				require.NoError(t, err, string(output))
			}

			assert.Contains(t, string(output), tc.want)
			assert.Equal(t, tc.start, strings.Contains(string(output), "STARTED"))
		})
	}
}
