package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/application"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/clock"
	"github.com/justtrackio/gosoline/pkg/funk"
	kernelPkg "github.com/justtrackio/gosoline/pkg/kernel"
	"github.com/justtrackio/gosoline/pkg/log"
)

type cmdNotFoundError struct {
	cmd      []string
	helpPath []string
}

func (e *cmdNotFoundError) Error() string {
	return fmt.Sprintf("unknown command %q", strings.Join(e.cmd, " "))
}

type applicationExitError struct {
	code int
}

func (e *applicationExitError) Error() string {
	return fmt.Sprintf("application exited with code %d", e.code)
}

// Cli wires command routing, option parsing, and gosoline application startup for command line programs.
type Cli struct {
	*Router

	name           string
	description    string
	helpLineLength int

	input      *Input
	flags      []Flag
	cliOptions []Option
	appOptions []application.Option
}

// NewCli creates a CLI with the default router and applies options on its first execution.
func NewCli(options ...Option) *Cli {
	router := NewRouter(nil)

	defaultAppOptions := []application.Option{
		application.WithConfigEnvKeyReplacer(cfg.DefaultEnvKeyReplacer),
		application.WithConfigSanitizers(cfg.TimeSanitizer),
	}

	return &Cli{
		Router:         router,
		helpLineLength: defaultHelpLineLength,
		flags:          []Flag{{Long: "config", Short: "c", Kind: FlagKindList, Description: "path to a YAML configuration file (repeatable)"}},
		cliOptions:     options,
		appOptions:     defaultAppOptions,
	}
}

// Run parses process arguments, resolves the selected command, and starts the configured gosoline application.
func (c *Cli) Run() {
	err := c.Execute(context.Background(), os.Args[1:])
	if err == nil {
		return
	}

	if cmdErr, ok := errors.AsType[*cmdNotFoundError](err); ok {
		if err := c.writeCmdNotFound(os.Stderr, os.Stdout, cmdErr); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	} else if c.input == nil || !c.writeHelpForNoModules(err, os.Stdout, os.Stderr, c.input.Arguments) {
		fmt.Fprintln(os.Stderr, err)
	}

	if exitErr, ok := errors.AsType[*applicationExitError](err); ok {
		os.Exit(exitErr.code)
	}

	os.Exit(1)
}

// Execute parses args (without the program name) and runs the selected command.
// It returns parsing, startup, and execution errors instead of exiting the process.
// Help is written to stdout. The caller's context is passed to the application.
// Executions on the same Cli must not run concurrently.
func (c *Cli) Execute(ctx context.Context, args []string) error {
	var err error
	var blueprint *Blueprint

	if err := ctx.Err(); err != nil {
		return err
	}

	for _, opt := range c.cliOptions {
		opt(c)
	}

	c.cliOptions = nil

	if c.input, err = NewInputWithRouter(args, c.Router, c.flags...); err != nil {
		return err
	}

	_, helpCommandRegistered := c.cmds[helpFlagName]

	helpCommand := helpCommandRegistered && len(c.input.Arguments) > 0 && c.input.Arguments[0] == helpFlagName
	if hasHelpFlag(c.input) || helpCommand {
		return c.writeHelp(os.Stdout, trimHelpCommand(c.input.Arguments)...)
	}

	if blueprint, err = NewBlueprint(c.Router, c.input, c.flags...); err != nil {
		return err
	}

	return c.runApp(ctx, blueprint)
}

func (c *Cli) runApp(ctx context.Context, blueprint *Blueprint) error {
	var err error
	var ker kernelPkg.Kernel
	var exitCode atomic.Int32

	appOptions := funk.Concat(c.appOptions, blueprint.AppOptions)
	appOptions = append(appOptions, application.WithConfigSetting("cli.cmd", blueprint.Cmd))
	appOptions = append(appOptions, application.WithConfigSetting("cli.args", blueprint.Args))

	for _, flag := range blueprint.Flags {
		appOptions = append(appOptions, flag.AppOptions...)

		if flag.Key == "config" {
			for _, path := range flag.Value.([]string) {
				appOptions = append(appOptions, application.WithConfigFile(path, "yml"))
			}
		}

		if flag.CustomKey != "" {
			appOptions = append(appOptions, application.WithConfigSetting(flag.CustomKey, flag.Value))
		}
	}

	ctx = blueprint.flagsContext(appctx.WithContainer(ctx))
	config := cfg.New(map[string]any{
		"app": map[string]any{
			"env":  "dev",
			"name": "gosoline",
		},
	})

	logger := log.NewLoggerWithInterfaces(clock.NewRealClock(), []log.Handler{})

	exitCode.Store(kernelPkg.ExitCodeErr)
	appOptions = append(appOptions, application.WithKernelExitHandler(func(code int) {
		exitCode.Store(int32(code))
	}))

	if ker, err = application.NewWithInterfaces(ctx, config, logger, appOptions...); err != nil {
		return fmt.Errorf("can not build application: %w", err)
	}

	ker.Run()
	if code := int(exitCode.Load()); code != kernelPkg.ExitCodeOk {
		return &applicationExitError{code: code}
	}

	return ctx.Err()
}

func (c *Cli) writeHelpForNoModules(err error, helpW io.Writer, errW io.Writer, helpPath []string) bool {
	if !errors.Is(err, kernelPkg.ErrNoModulesToRun) {
		return false
	}

	if err := c.writeHelp(helpW, helpPath...); err != nil {
		if err := fprintf(errW, "%s\n", err); err != nil {
			return true
		}
	}

	return true
}
