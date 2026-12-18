package cli

import (
	"fmt"
	"os"
	"strings"
)

const helpFlagName = "help"

// InputFlag is a parsed command line flag name and value pair.
type InputFlag struct {
	Name  string
	Value string
}

// Input contains the parsed command line arguments and flags.
type Input struct {
	Arguments   []string
	Flags       []InputFlag
	definitions map[string]Flag
	seen        map[string]bool
}

// NewInput parses the current process command line arguments.
func NewInput(flags ...Flag) (*Input, error) {
	return NewInputWithArgs(os.Args[1:], flags...)
}

// NewInputWithArgs parses arguments using optional flag definitions. Boolean flags
// never consume the next argument; explicit boolean values must use =.
func NewInputWithArgs(args []string, flags ...Flag) (*Input, error) {
	var err error
	var input *Input

	if input, err = newInputWithArgs(args, flags...); err != nil {
		return nil, err
	}

	return input, nil
}

// newInputWithArgs retains positional arguments on errors so routing can report
// the selected scope's error instead of an unrelated scope's unknown flag.
func newInputWithArgs(args []string, flags ...Flag) (*Input, error) {
	input := &Input{
		Arguments:   make([]string, 0),
		Flags:       make([]InputFlag, 0),
		definitions: make(map[string]Flag),
		seen:        make(map[string]bool),
	}

	for _, flag := range flags {
		if flag.Long != "" {
			input.definitions[flag.Long] = flag
		}

		if flag.Short != "" {
			input.definitions[flag.Short] = flag
		}
	}

	help := Flag{Long: helpFlagName, Short: "h", Kind: FlagKindBool}
	input.definitions[helpFlagName] = help
	input.definitions["h"] = help
	var firstErr error

	for i := 0; i < len(args); i++ {
		arg := args[i]
		var err error

		switch {
		case arg == "--":
			input.Arguments = append(input.Arguments, args[i+1:]...)
			i = len(args)
		case !strings.HasPrefix(arg, "-"):
			input.Arguments = append(input.Arguments, arg)
		case arg == "-":
			err = invalidInputError("argument", arg)
		case strings.HasPrefix(arg, "--"):
			err = input.parseLongFlag(args, &i)
		default:
			err = input.parseShortFlags(args, &i)
		}

		if firstErr == nil {
			firstErr = err
		}
	}

	if firstErr != nil {
		return input, firstErr
	}

	for _, flag := range flags {
		if _, err := flagParse(nil, flag); err != nil {
			return input, err
		}
	}

	return input, firstErr
}

func (i *Input) parseLongFlag(args []string, idx *int) error {
	flag := args[*idx][2:]

	if separator := strings.Index(flag, "="); separator >= 0 {
		return i.addFlag(flag[:separator], flag[separator+1:])
	}

	return i.addFlagWithOptionalValue(args, idx, flag)
}

func (i *Input) parseShortFlags(args []string, idx *int) error {
	flag := args[*idx][1:]

	if separator := strings.Index(flag, "="); separator >= 0 {
		return i.addFlag(flag[:separator], flag[separator+1:])
	}

	isCombinedShortFlags := true
	for _, r := range flag {
		if r < 'a' || r > 'z' {
			isCombinedShortFlags = false

			break
		}
	}

	if !isCombinedShortFlags {
		return i.addFlagWithOptionalValue(args, idx, flag)
	}

	if len(flag) == 1 {
		return i.addFlagWithOptionalValue(args, idx, flag)
	}

	for _, shortFlag := range flag {
		if def, ok := i.definitions[string(shortFlag)]; ok && def.Kind != FlagKindBool {
			return fmt.Errorf("flag -%c requires a value and cannot be grouped", shortFlag)
		}

		if err := i.addFlag(string(shortFlag), "true"); err != nil {
			return err
		}
	}

	return nil
}

func (i *Input) addFlagWithOptionalValue(args []string, idx *int, flag string) error {
	var ok bool
	var def Flag

	if def, ok = i.definitions[flag]; !ok {
		return i.addFlag(flag, "")
	}

	if def.Kind == FlagKindBool {
		return i.addFlag(flag, "true")
	}

	if next := *idx + 1; next < len(args) && i.isFlagValue(args[next], def.Kind) {
		*idx = next
		if err := i.addFlag(flag, args[next]); err != nil {
			return err
		}

		return nil
	}

	return fmt.Errorf("missing value for flag --%s", def.Long)
}

func (i *Input) addFlag(name string, value string) error {
	var ok bool
	var def Flag

	if !isValidInputName(name) {
		return invalidInputError("flag", name)
	}

	if def, ok = i.definitions[name]; !ok {
		return fmt.Errorf("unknown flag %q", name)
	}

	if i.seen[def.Long] && def.Kind != FlagKindList {
		return fmt.Errorf("repeated scalar flag --%s", def.Long)
	}

	i.seen[def.Long] = true
	if _, err := parseFlagValue(value, def.Kind); err != nil {
		return fmt.Errorf("invalid %s value %q for flag --%s: %w", def.Kind, value, def.Long, err)
	}

	i.Flags = append(i.Flags, InputFlag{
		Name:  name,
		Value: value,
	})

	return nil
}

func (i *Input) isFlagValue(value string, kind FlagKind) bool {
	if !strings.HasPrefix(value, "-") {
		return true
	}

	if len(value) < 2 || value[0] != '-' || (value[1] < '0' || value[1] > '9') && value[1] != '.' {
		return false
	}

	return kind == FlagKindInt || kind == FlagKindUint || kind == FlagKindFloat || kind == FlagKindDuration
}

func isValidInputName(name string) bool {
	if name == "" {
		return false
	}

	hasNonHyphen := false
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
			hasNonHyphen = true
		case r >= 'A' && r <= 'Z':
			hasNonHyphen = true
		case r >= '0' && r <= '9':
			hasNonHyphen = true
		case r == '_':
			hasNonHyphen = true
		case r == '-':
		default:
			return false
		}
	}

	return hasNonHyphen
}

func invalidInputError(kind string, value string) error {
	return invalidCliNameError(kind, value)
}
