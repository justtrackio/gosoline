# CLI flags

Declare flags on `Cmd.Flags`, `Group.Flags`, or globally with `WithFlag`.
Commands inherit their group and global flags, not flags from other commands.
Flags can appear before or after the selected command. `Cli.Run` rejects invalid
input on stderr before it builds the application. There is one parser, with no
legacy or strict-mode option.

Unknown flags, missing values, invalid typed values, and repeated scalar flags
are errors. Short and long aliases count as the same flag. Only lists repeat.
`--` stops flag parsing. Grouped short flags must all be boolean switches.

| Kind | Value |
|---|---|
| `FlagKindString` (also the empty kind) | `string` |
| `FlagKindBool` | `bool` |
| `FlagKindList` | `[]string`, in occurrence order |
| `FlagKindInt` | decimal `int64` |
| `FlagKindUint` | decimal `uint64` |
| `FlagKindFloat` | finite `float64` |
| `FlagKindDuration` | `time.Duration`, for example `1m30s` |

```go
cli.Flag{Long: "execute", Short: "e", Kind: cli.FlagKindBool}
cli.Flag{Long: "confirm", Kind: cli.FlagKindString}
cli.Flag{Long: "count", Kind: cli.FlagKindInt, Default: "10"}
cli.Flag{Long: "label", Short: "l", Kind: cli.FlagKindList}
```

`--execute` means true and does not consume the next argument. Use
`--execute=false` or `-e=false` for false. Absent switches default to false.
String flags require values: bare `--confirm` is an error, while `--confirm=true`
is the literal string `"true"`. Empty strings are valid with `--confirm=`.
Signed numbers and durations support separate negative values, such as
`--count -12`. Integers use base ten, including values with leading zeroes.
Overflow and invalid defaults are errors, even when an explicit value overrides
the default. A nonempty `Flag.Default` supplies an absent value; a list default
supplies one element. Other absent values remain zero when bound.

## Bind flags separately from application configuration

```go
type Flags struct {
    BusinessUnitID uint64 `cfg:"business_unit_id" validate:"required"`
    Execute        bool   `cfg:"execute"`
    Confirm        string `cfg:"confirm" validate:"required_if=Execute true"`
}

flags, err := cli.UnmarshalFlags[Flags](ctx)
```

Pass the module factory or handler context, **not** `cfg.Config`.
`UnmarshalFlags` binds already parsed values and declared `Flag.Default` values.
Hyphens in flag names become underscores for `cfg` field tags. Struct-tag
validation runs after binding, including cross-field rules such as `required_if`.
Struct `default` tags do not supply flag values.

Environment variables and configuration files cannot supply or override these
values. `UnmarshalFlags` returns an error outside a CLI context. There is no
`UnmarshalExplicitFlags` helper. Application settings remain available through
the factory's separate `cfg.Config` argument. `Flag.CfgKey` can also copy a flag
value into regular application configuration; this does not change flag binding.
Do not use regular configuration to authorize destructive CLI actions.

`Cli` registers `--config/-c` as a repeatable global list flag. Each path loads a
YAML configuration file in occurrence order using the already parsed values.
Do not add `application.WithConfigFileFlag` or `WithConfigFlags` to parse argv
again. Files affect application configuration, not `UnmarshalFlags`.

## Load configuration from AWS Systems Manager Parameter Store

Register the SSM provider on the CLI:

```go
root := cli.NewCli(cli.WithAppOptions(
    application.WithConfigProvider("ssm", ssm.ConfigProvider),
))
```

Import `ssm` from `github.com/justtrackio/gosoline/pkg/cloud/aws/ssm`.
For an application without `pkg/cli`, pass the same application option alongside
`application.WithConfigFileFlag`.

Create `config.ssm.yaml` with explicit mappings from config keys to parameter names:

```yaml
$provider: ssm
client: default
parameters:
  db.default.password: /{app.env}/{app.name}/db/password
  redis.default.password: /shared/redis/password
```

```sh
./app --config config.yaml --config config.ssm.yaml --config config.local.yaml
```

`$provider` selects the loader. The filename is arbitrary. Set the application
identity and AWS client settings in `config.yaml` or the environment before
loading the SSM file. `client` selects `cloud.aws.ssm.clients.<name>` and
defaults to `default`. Parameter names support Gosoline identity placeholders.

At startup the provider reads each parameter with decryption enabled. Only the
resolved values enter the configuration. Later files can override them, and
environment overrides still apply. An unknown provider, invalid mapping or
failed lookup stops startup. `cfg.DebugConfig` uses its usual key and value
checks, which can miss short secrets under names such as `auth.pin`.
Only load trusted files: they can request parameters
accessible to the application's AWS credentials.

## Parsing and help

Use `Execute` to run a CLI without terminating the process:

```go
err := root.Execute(ctx, []string{"run", "--execute=false"})
```

Arguments exclude the program name. Parsing and startup errors are returned,
not printed. Help and version output still go to stdout. The caller's context
is passed to module factories and handlers. A canceled context returns an error.
CLI options apply once; sequential calls use fresh parsed flags and application
containers. Do not execute the same `Cli` concurrently.

`Execute` owns the kernel exit handler and returns an error for a nonzero kernel
exit code. Runtime errors contain the exit code; the kernel logs the underlying
module error. Existing kernel shutdown timeouts and signal handling still apply.
`Run()` wraps `Execute(context.Background(), os.Args[1:])`, reports errors, and
exits on failure. It also shows help for unknown commands or an empty application.

For parsing without application startup, use
`NewInputWithRouter(args, router, globalFlags...)`, then
`NewBlueprint(router, input, globalFlags...)`. For flat definitions, use
`NewInputWithArgs(args, flags...)`. Calls without definitions accept only built-in
help switches. Framework config registration belongs to `Cli`.

Set `Cmd.ValidateArgs` to check positional arguments. `NewBlueprint` returns its
error. `Cmd.Arguments` controls help text only. Help requests skip positional
validation and do not require application startup.
