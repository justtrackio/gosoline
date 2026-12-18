package cli

import (
	"context"
	"fmt"

	"github.com/go-playground/validator/v10"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/mapx"
)

type flagsContextKey struct{}

// UnmarshalFlags binds parsed CLI values and flag defaults, then validates the result.
// It uses cfg field tags, but never reads application configuration, environment,
// or struct default tags.
func UnmarshalFlags[T any](ctx context.Context) (*T, error) {
	var ok bool
	var err error
	var settings T
	var values map[string]any
	var st *mapx.Struct

	if values, ok = ctx.Value(flagsContextKey{}).(map[string]any); !ok {
		return nil, fmt.Errorf("CLI flags are not available in this context")
	}

	if st, err = mapx.NewStruct(&settings, &mapx.StructSettings{FieldTag: "cfg"}); err != nil {
		return nil, fmt.Errorf("failed to bind flags: %w", err)
	}

	if err = st.Write(mapx.NewMapX(values)); err != nil {
		return nil, fmt.Errorf("failed to unmarshal flags: %w", err)
	}

	if err = validator.New().Struct(&settings); err != nil {
		return nil, fmt.Errorf("invalid CLI flags: %w", err)
	}

	return &settings, nil
}

// GetArguments returns the positional arguments from the application's cli.args configuration section.
func GetArguments(config cfg.Config) ([]string, error) {
	return config.GetStringSlice("cli.args", []string{})
}
