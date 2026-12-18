package ssm

import (
	"context"
	"fmt"
	"strings"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/log"
)

// ConfigProvider loads required Parameter Store values into explicitly mapped config keys.
// Register it with application.WithConfigProvider("ssm", ssm.ConfigProvider).
func ConfigProvider(ctx context.Context, config cfg.Config, logger log.Logger, settings map[string]any) (map[string]any, error) {
	var err error
	var names map[string]string
	var manager SimpleSystemsManager
	var value string

	for key := range settings {
		if key != "client" && key != "parameters" {
			return nil, fmt.Errorf("unknown SSM provider setting %q", key)
		}
	}

	client := "default"
	if raw, exists := settings["client"]; exists {
		name, ok := raw.(string)
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("client must be a non-empty string")
		}

		client = name
	}

	parameters, ok := settings["parameters"].(map[string]any)
	if !ok || len(parameters) == 0 {
		return nil, fmt.Errorf("parameters must be a non-empty mapping of config keys to parameter names")
	}

	if names, err = parameterNames(config, parameters); err != nil {
		return nil, err
	}

	if manager, err = NewSimpleSystemsManager(ctx, config, logger, client); err != nil {
		return nil, fmt.Errorf("can not initialize SSM client %q: %w", client, err)
	}

	values := make(map[string]any, len(names))
	for key, name := range names {
		if value, err = manager.GetParameter(ctx, name); err != nil {
			return nil, fmt.Errorf("can not load SSM parameter for config key %q: %w", key, err)
		}

		values[key] = value
	}

	return values, nil
}

func parameterNames(config cfg.Config, parameters map[string]any) (map[string]string, error) {
	var ok bool
	var err error
	var pattern string
	var identity cfg.Identity

	if identity, err = cfg.GetAppIdentity(config); err != nil {
		return nil, fmt.Errorf("can not read app identity for SSM parameters: %w", err)
	}

	names := make(map[string]string, len(parameters))
	for key, value := range parameters {
		if strings.ContainsAny(key, `[]\`) {
			return nil, fmt.Errorf("invalid dotted config key %q", key)
		}

		parts := strings.Split(key, ".")
		for i, part := range parts {
			if part == "" || part != strings.TrimSpace(part) {
				return nil, fmt.Errorf("invalid dotted config key %q", key)
			}

			prefix := strings.Join(parts[:i], ".")
			if _, exists := parameters[prefix]; i > 0 && exists {
				return nil, fmt.Errorf("conflicting config keys %q and %q", prefix, key)
			}
		}

		if pattern, ok = value.(string); !ok {
			return nil, fmt.Errorf("parameter name for config key %q must be a string", key)
		}

		if names[key], err = identity.Format(pattern, "/"); err != nil {
			return nil, fmt.Errorf("invalid parameter name for config key %q: %w", key, err)
		}
	}

	return names, nil
}
