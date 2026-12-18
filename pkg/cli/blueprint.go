package cli

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/justtrackio/gosoline/pkg/application"
)

// BlueprintFlag contains the resolved value and configuration bindings for a matched CLI flag.
type BlueprintFlag struct {
	Key        string
	CustomKey  string
	Value      any
	AppOptions []application.Option
}

// Blueprint describes the command, arguments, flags, and application options selected from parsed CLI input.
type Blueprint struct {
	Cmd        []string
	Args       []string
	Flags      []BlueprintFlag
	AppOptions []application.Option
}

// NewBlueprint resolves parsed input against a router and returns the command blueprint to execute.
func NewBlueprint(router *Router, input *Input, globalFlags ...Flag) (*Blueprint, error) {
	if err := validateRouter(router); err != nil {
		return nil, err
	}

	cmdArgs := make([]string, 0)
	args := make([]string, 0)
	flags := append([]Flag(nil), globalFlags...)
	appOptions := make([]application.Option, 0)

	for i, arg := range input.Arguments {
		if group, ok := router.groups[arg]; ok {
			router = group.child
			cmdArgs = append(cmdArgs, arg)
			flags = append(flags, group.Flags...)
			appOptions = append(appOptions, group.AppOptions...)

			continue
		}

		if cmd, ok := router.cmds[arg]; ok {
			cmdArgs = append(cmdArgs, arg)

			if next := i + 1; next < len(input.Arguments) {
				args = input.Arguments[next:]
			}

			return newBlueprint(cmd, cmdArgs, args, flags, appOptions, input)
		}

		unknownCmd := append(append([]string(nil), cmdArgs...), arg)

		return nil, &cmdNotFoundError{
			cmd:      unknownCmd,
			helpPath: cmdArgs,
		}
	}

	return newBlueprint(router.defaultCmd, cmdArgs, args, flags, appOptions, input)
}

func newBlueprint(cmd Cmd, cmdArgs []string, args []string, flags []Flag, appOptions []application.Option, input *Input) (*Blueprint, error) {
	var err error
	var bf *BlueprintFlag

	flags = append(flags, cmd.Flags...)
	blueFlags := make([]BlueprintFlag, 0)

	for _, value := range input.Flags {
		if value.Name == "help" || value.Name == "h" {
			continue
		}

		found := false
		for _, flag := range flags {
			found = found || flagMatches(value, flag)
		}

		if !found {
			return nil, fmt.Errorf("unknown flag %q", value.Name)
		}
	}

	for _, flag := range flags {
		if flag.Kind == "" {
			flag.Kind = FlagKindString
		}

		if bf, err = flagParse(input.Flags, flag); err != nil {
			return nil, err
		}

		if bf != nil {
			blueFlags = append(blueFlags, *bf)
		}
	}

	if cmd.ValidateArgs != nil && !hasHelpFlag(input) {
		if err := cmd.ValidateArgs(args); err != nil {
			return nil, err
		}
	}

	return &Blueprint{
		Cmd:        cmdArgs,
		Args:       args,
		Flags:      blueFlags,
		AppOptions: append(appOptions, cmd.AppOptions...),
	}, nil
}

func (b *Blueprint) flagsContext(ctx context.Context) context.Context {
	values := make(map[string]any)
	for _, flag := range b.Flags {
		values[strings.ReplaceAll(flag.Key, "-", "_")] = flag.Value
	}

	return context.WithValue(ctx, flagsContextKey{}, values)
}

func validateRouter(router *Router) error {
	if router.defaultCmd.Name != "" && !isValidInputName(router.defaultCmd.Name) {
		return invalidCliNameError("command", router.defaultCmd.Name)
	}

	for _, group := range router.groups {
		if !isValidInputName(group.Name) {
			return invalidCliNameError("group", group.Name)
		}

		if err := validateRouter(group.child); err != nil {
			return err
		}
	}

	for _, cmd := range router.cmds {
		if !isValidInputName(cmd.Name) {
			return invalidCliNameError("command", cmd.Name)
		}
	}

	return nil
}

func invalidCliNameError(kind string, value string) error {
	return fmt.Errorf("invalid cli %s %q: must contain only alphanumeric characters, hyphens, or underscores", kind, value)
}

func flagParse(input []InputFlag, flag Flag) (*BlueprintFlag, error) {
	value := flag.Default
	if value == "" && flag.Kind == FlagKindBool {
		value = "false"
	}

	if _, err := parseFlagValue(value, flag.Kind); err != nil && (value != "" || !knownFlagKind(flag.Kind)) {
		return nil, fmt.Errorf("invalid default for flag %q: %w", flag.Long, err)
	}

	values := []string{}
	for _, item := range input {
		if flagMatches(item, flag) {
			values = append(values, item.Value)
		}
	}

	if len(values) > 1 && flag.Kind != FlagKindList {
		return nil, fmt.Errorf("repeated scalar flag --%s", flag.Long)
	}

	if len(values) == 0 {
		if value == "" {
			return nil, nil
		}

		values = append(values, value)
	}

	var err error
	var parsed any

	if flag.Kind == FlagKindList {
		parsed = values
	} else {
		parsed, err = parseFlagValue(values[0], flag.Kind)
	}

	if err != nil {
		return nil, fmt.Errorf("invalid %s value %q for flag %q: %w", flag.Kind, values[0], flag.Long, err)
	}

	return &BlueprintFlag{Key: flag.Long, CustomKey: flag.CfgKey, Value: parsed, AppOptions: flag.AppOptions}, nil
}

func flagMatches(inputFlag InputFlag, flag Flag) bool {
	return inputFlag.Name == flag.Short || inputFlag.Name == flag.Long
}

func knownFlagKind(kind FlagKind) bool {
	switch kind {
	case "", FlagKindString, FlagKindList, FlagKindBool, FlagKindInt, FlagKindUint, FlagKindFloat, FlagKindDuration:
		return true
	default:
		return false
	}
}

func parseFlagValue(value string, kind FlagKind) (any, error) {
	switch kind {
	case "", FlagKindString, FlagKindList:
		return value, nil
	case FlagKindBool:
		return strconv.ParseBool(value)
	case FlagKindInt:
		return strconv.ParseInt(value, 10, 64)
	case FlagKindUint:
		return strconv.ParseUint(value, 10, 64)
	case FlagKindFloat:
		v, err := strconv.ParseFloat(value, 64)
		if err == nil && (math.IsNaN(v) || math.IsInf(v, 0)) {
			err = fmt.Errorf("must be finite")
		}

		return v, err
	case FlagKindDuration:
		return time.ParseDuration(value)
	default:
		return nil, fmt.Errorf("unsupported cli flag kind %q", kind)
	}
}
