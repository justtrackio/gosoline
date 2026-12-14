package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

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

// NewCli creates a CLI with the default router and applies the provided options when Run is called.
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
	var err error
	var blueprint *Blueprint

	for _, opt := range c.cliOptions {
		opt(c)
	}

	if c.input, err = NewInputWithRouter(os.Args[1:], c.Router, c.flags...); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	_, helpCommandRegistered := c.cmds[helpFlagName]

	helpCommand := helpCommandRegistered && len(c.input.Arguments) > 0 && c.input.Arguments[0] == helpFlagName
	if hasHelpFlag(c.input) || helpCommand {
		if err := c.writeHelp(os.Stdout, trimHelpCommand(c.input.Arguments)...); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		return
	}

	if blueprint, err = NewBlueprint(c.Router, c.input, c.flags...); err != nil {
		if cmdErr, ok := err.(*cmdNotFoundError); ok {
			if err := c.writeCmdNotFound(os.Stderr, os.Stdout, cmdErr); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}

			os.Exit(1)
		}

		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	c.runApp(blueprint)
}

func (c *Cli) runApp(blueprint *Blueprint) {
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

	ctx := blueprint.flagsContext(appctx.WithContainer(context.Background()))
	config := cfg.New(map[string]any{
		"app": map[string]any{
			"env":  "dev",
			"name": "gosoline",
		},
	})

	logger := log.NewLoggerWithInterfaces(clock.NewRealClock(), []log.Handler{})

	var err error
	var ker kernelPkg.Kernel

	if ker, err = application.NewWithInterfaces(ctx, config, logger, appOptions...); err != nil {
		if c.writeHelpForNoModules(err, os.Stdout, os.Stderr, blueprint.Cmd) {
			os.Exit(1)
		}

		fmt.Fprintf(os.Stderr, "can not build application: %v\n", err)
		os.Exit(1)
	}

	ker.Run()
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
