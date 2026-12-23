package cfg

import (
	"fmt"
	"os"
	"strings"

	"github.com/justtrackio/gosoline/pkg/encoding/json"
	"github.com/justtrackio/gosoline/pkg/encoding/yaml"
)

type unmarshaller func(data []byte, v any) error

var unmarshallers = map[string]unmarshaller{
	"json": json.Unmarshal,
	"yaml": yaml.Unmarshal,
	"yml":  yaml.Unmarshal,
}

func readConfigFromBytes(cfg *config, bytes []byte, format string) error {
	var ok bool
	var err error
	var unmarshal unmarshaller
	var provider Provider

	settings := make(map[string]any)

	if unmarshal, ok = unmarshallers[format]; !ok {
		return fmt.Errorf("unknown format: %s", format)
	}

	if err = unmarshal(bytes, &settings); err != nil {
		return fmt.Errorf("can not unmarshal config bytes of format %q: %w", format, err)
	}

	value, exists := settings["$provider"]
	if !exists {
		return cfg.mergeMsi(".", settings)
	}

	name, ok := value.(string)
	if !ok || strings.TrimSpace(name) == "" {
		return fmt.Errorf("$provider must be a non-empty string")
	}

	if provider, ok = cfg.providers[name]; !ok {
		return fmt.Errorf("unknown config provider %q", name)
	}

	delete(settings, "$provider")

	if settings, err = provider(cfg, settings); err != nil {
		return fmt.Errorf("can not resolve config provider %q: %w", name, err)
	}

	return cfg.mergeMsi(".", settings)
}

func readConfigFromFile(cfg *config, filePath string, fileType string) error {
	if filePath == "" {
		return nil
	}

	var err, errWd error
	var bytes []byte
	var wd string

	if bytes, err = os.ReadFile(filePath); err != nil {
		if wd, errWd = os.Getwd(); errWd != nil {
			wd = errWd.Error()
		}

		return fmt.Errorf("can not read config file %q in directory %q: %w", filePath, wd, err)
	}

	if err = readConfigFromBytes(cfg, bytes, fileType); err != nil {
		return fmt.Errorf("can not load config file %q: %w", filePath, err)
	}

	return nil
}
