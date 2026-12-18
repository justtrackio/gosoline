package cfg

// Provider resolves a document's settings (excluding $provider) into values to merge.
type Provider func(config Config, settings map[string]any) (map[string]any, error)
