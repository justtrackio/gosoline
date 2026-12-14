package main

import (
	"context"
	"fmt"

	"github.com/justtrackio/gosoline/pkg/application"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/cli"
	"github.com/justtrackio/gosoline/pkg/kernel"
	"github.com/justtrackio/gosoline/pkg/log"
)

func main() {
	root := cli.NewCli()

	root.Cmd(cli.Cmd{
		Name: "test",
		AppOptions: []application.Option{
			application.WithModuleFactory("main", cliDebug),
		},
	})

	root.Cmd(cli.Cmd{
		Name: "flagged",
		Flags: []cli.Flag{
			{Short: "s", Long: "short", CfgKey: "", Default: "Hubert", Description: ""},
			{Long: "count", Kind: cli.FlagKindInt, Default: "10"},
			{Long: "execute", Kind: cli.FlagKindBool},
			{Long: "confirm"},
		},
		AppOptions: []application.Option{
			application.WithModuleFactory("main", cliDebug),
		},
	})

	root.Run()
}

type flags struct {
	Short   string `cfg:"short"`
	Count   int64  `cfg:"count"`
	Execute bool   `cfg:"execute"`
	Confirm string `cfg:"confirm" validate:"required_if=Execute true"`
}

var cliDebug = cli.WithRunFunc(func(ctx context.Context, config cfg.Config, logger log.Logger) (kernel.ModuleRunFunc, error) {
	var err error
	var settings *flags

	if settings, err = cli.UnmarshalFlags[flags](ctx); err != nil {
		return nil, err
	}

	return func(ctx context.Context) error {
		fmt.Println(settings)

		return nil
	}, nil
})
