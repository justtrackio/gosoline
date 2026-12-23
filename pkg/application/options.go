package application

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/jessevdk/go-flags"
	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/clock"
	taskRunner "github.com/justtrackio/gosoline/pkg/conc/task_runner"
	"github.com/justtrackio/gosoline/pkg/exec"
	"github.com/justtrackio/gosoline/pkg/fixtures"
	"github.com/justtrackio/gosoline/pkg/fixtures/provider"
	"github.com/justtrackio/gosoline/pkg/httpserver"
	kernelPkg "github.com/justtrackio/gosoline/pkg/kernel"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/justtrackio/gosoline/pkg/mapx"
	"github.com/justtrackio/gosoline/pkg/metric"
	"github.com/justtrackio/gosoline/pkg/share"
	"github.com/justtrackio/gosoline/pkg/smpl"
	"github.com/justtrackio/gosoline/pkg/stream"
	"github.com/justtrackio/gosoline/pkg/tracing"
)

type (
	Option       func(app *App)
	ConfigOption func(config cfg.GosoConf) error
	LoggerOption func(config cfg.GosoConf, logger log.GosoLogger) error
	KernelOption func(config cfg.GosoConf) kernelPkg.Option
	SetupOption  func(ctx context.Context, config cfg.GosoConf, logger log.GosoLogger) error
)

// ConfigProvider resolves a document using the configuration loaded so far and the startup logger.
type ConfigProvider func(ctx context.Context, config cfg.Config, logger log.Logger, settings map[string]any) (map[string]any, error)

func WithAppCtxValue[T any](valueFactory appctx.ContextValueFactory[T]) Option {
	return func(app *App) {
		app.addSetupOption(func(ctx context.Context, config cfg.GosoConf, logger log.GosoLogger) error {
			key, provider := valueFactory()
			_, err := appctx.Provide(ctx, key, func() (T, error) {
				return provider(ctx, config, logger)
			})

			return err
		})
	}
}

func WithConfigEnvKeyPrefix(prefix string) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			prefix = strings.ReplaceAll(prefix, "-", "_")

			return config.Option(cfg.WithEnvKeyPrefix(prefix))
		})
	}
}

func WithConfigEnvKeyReplacer(replacer *strings.Replacer) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			if err := config.Option(cfg.WithEnvKeyReplacer(replacer)); err != nil {
				return err
			}

			return nil
		})
	}
}

func WithConfigCallback(call func(config cfg.GosoConf) error) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			return call(config)
		})
	}
}

func WithConfigDebug(app *App) {
	app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
		return kernelPkg.WithMiddlewareFactory(func(ctx context.Context, config cfg.Config, logger log.Logger) (kernelPkg.Middleware, error) {
			return func(next kernelPkg.MiddlewareHandler) kernelPkg.MiddlewareHandler {
				return func(ctx context.Context) {
					if err := cfg.DebugConfig(ctx, config, logger); err != nil {
						logger.Error(ctx, "can not debug config: %w", err)
					}

					next(ctx)
				}
			}, nil
		}, kernelPkg.PositionEnd)
	})
}

// WithConfigProvider registers a named $provider before any configuration files or bytes are loaded.
func WithConfigProvider(name string, provider ConfigProvider) Option {
	return func(app *App) {
		app.configProviders = append(app.configProviders, func(ctx context.Context, config cfg.GosoConf, logger log.GosoLogger) error {
			if provider == nil {
				return fmt.Errorf("nil config provider %q", name)
			}

			return config.Option(cfg.WithProvider(name, func(current cfg.Config, settings map[string]any) (map[string]any, error) {
				return provider(ctx, current, logger, settings)
			}))
		})
	}
}

func WithConfigBytes(bytes []byte, format string) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			return config.Option(cfg.WithConfigBytes(bytes, format))
		})
	}
}

func WithConfigFile(filePath string, fileType string) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			return config.Option(cfg.WithConfigFile(filePath, fileType))
		})
	}
}

func WithConfigFlags(args []string, opts any) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			if _, err := flags.NewParser(opts, flags.IgnoreUnknown).ParseArgs(args); err != nil {
				return fmt.Errorf("can not parse command line flags: %w", err)
			}

			st, err := mapx.NewStruct(opts, &mapx.StructSettings{
				FieldTag:   "cfg",
				DefaultTag: "default",
			})
			if err != nil {
				return fmt.Errorf("can create mapx from flag struct: %w", err)
			}

			mpx, err := st.Read()
			if err != nil {
				return fmt.Errorf("can read flag struct with mapx: %w", err)
			}

			msi := mpx.Msi()
			if err = config.Option(cfg.WithConfigMap(msi)); err != nil {
				return fmt.Errorf("can not set config map: %w", err)
			}

			return nil
		})
	}
}

func WithConfigFileFlag(app *App) {
	app.addConfigOption(func(config cfg.GosoConf) error {
		var opts struct {
			Config []string `long:"config" short:"c"`
		}

		if _, err := flags.NewParser(&opts, flags.IgnoreUnknown).ParseArgs(os.Args); err != nil {
			return fmt.Errorf("can not parse command line flags: %w", err)
		}

		var options []cfg.Option
		for _, configFile := range opts.Config {
			options = append(options, cfg.WithConfigFile(configFile, "yml"))
		}

		return config.Option(options...)
	})
}

func WithConfigMap(configMap map[string]any, mergeOptions ...cfg.MergeOption) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			return config.Option(cfg.WithConfigMap(configMap, mergeOptions...))
		})
	}
}

func WithConfigPostProcessor(processor cfg.PostProcessor) Option {
	return func(app *App) {
		app.configPostProcessors = append(app.configPostProcessors, processor)
	}
}

func WithConfigSanitizers(sanitizers ...cfg.Sanitizer) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			return config.Option(cfg.WithSanitizers(sanitizers...))
		})
	}
}

func WithConfigSetting(key string, settings any) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			return config.Option(cfg.WithConfigSetting(key, settings))
		})
	}
}

func WithHttpHealthCheck(app *App) {
	WithModuleFactory("http-health-check", httpserver.NewHealthCheck())(app)
}

func WithExecBackoffInfinite(app *App) {
	app.addConfigOption(func(config cfg.GosoConf) error {
		return config.Option(cfg.WithConfigSetting("exec.backoff.type", "infinite"))
	})
}

func WithExecBackoffSettings(settings *exec.BackoffSettings) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			return config.Option(cfg.WithConfigSetting("exec.backoff", settings, cfg.SkipExisting))
		})
	}
}

func WithHttpServerShares(app *App) {
	app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
		return kernelPkg.WithMiddlewareFactory(share.KernelMiddlewareShares, kernelPkg.PositionEnd)
	})
}

func WithFixtureSetFactory(group string, factory fixtures.FixtureSetsFactory) Option {
	return func(app *App) {
		app.addSetupOption(func(ctx context.Context, config cfg.GosoConf, logger log.GosoLogger) error {
			return fixtures.AddFixtureSetFactory(ctx, group, factory)
		})
	}
}

func WithFixtureSetFactories(factories map[string]fixtures.FixtureSetsFactory) Option {
	return func(app *App) {
		app.addConfigOption(func(config cfg.GosoConf) error {
			return config.Option(
				cfg.WithConfigSetting("httpserver.fixtures-provider.enabled", false),
				cfg.WithConfigSetting("httpserver.fixtures-provider.port", 8050),
			)
		})

		app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
			return kernelPkg.WithModuleFactory("httpserver-fixtures-provider", provider.NewFixturesProviderHttpServerModule, kernelPkg.ModuleStage(kernelPkg.StageService))
		})

		app.addSetupOption(func(ctx context.Context, config cfg.GosoConf, logger log.GosoLogger) error {
			for group, factory := range factories {
				if err := fixtures.AddFixtureSetFactory(ctx, group, factory); err != nil {
					return err
				}
			}

			return nil
		})
	}
}

func WithFixtureSetPostProcessorFactories(factories ...fixtures.PostProcessorFactory) Option {
	return func(app *App) {
		app.addSetupOption(func(ctx context.Context, config cfg.GosoConf, logger log.GosoLogger) error {
			return fixtures.AddFixtureSetPostProcessorFactory(ctx, factories...)
		})
	}
}

func WithKernelExitHandler(handler kernelPkg.ExitHandler) Option {
	return func(app *App) {
		app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
			return kernelPkg.WithExitHandler(handler)
		})
	}
}

func WithKinsumerAutoscaleModule(kinsumerInputName string) Option {
	return func(app *App) {
		app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
			return kernelPkg.WithModuleMultiFactory(stream.KinsumerAutoscaleModuleFactory(kinsumerInputName))
		})
	}
}

func WithLoggerApplicationTag(tag string) Option {
	return func(app *App) {
		app.addLoggerOption(func(config cfg.GosoConf, logger log.GosoLogger) error {
			identity, err := cfg.GetAppIdentity(config)
			if err != nil {
				return fmt.Errorf("can not get app identity to set tag on logger: %w", err)
			}

			if _, ok := identity.Tags[tag]; !ok {
				return fmt.Errorf("app identity does not have tag %q to set on logger", tag)
			}

			return logger.Option(log.WithFields(map[string]any{
				tag: identity.Tags[tag],
			}))
		})
	}
}

func WithLoggerApplicationName(app *App) {
	app.addLoggerOption(func(config cfg.GosoConf, logger log.GosoLogger) error {
		identity, err := cfg.GetAppIdentity(config)
		if err != nil {
			return fmt.Errorf("can not get app identity to set application on logger: %w", err)
		}

		return logger.Option(log.WithFields(map[string]any{
			"application": identity.Name,
		}))
	})
}

func WithLoggerContextFieldsMessageEncoder(app *App) {
	app.addLoggerOption(func(config cfg.GosoConf, logger log.GosoLogger) error {
		stream.AddDefaultEncodeHandler(log.NewMessageWithLoggingFieldsEncoder(config, logger))

		return nil
	})
}

func WithLoggerContextFieldsResolver(resolver ...log.ContextFieldsResolverFunction) Option {
	return func(app *App) {
		app.addLoggerOption(func(_ cfg.GosoConf, logger log.GosoLogger) error {
			return logger.Option(log.WithContextFieldsResolver(resolver...))
		})
	}
}

func WithLoggerHandlers(handler ...log.Handler) Option {
	return func(app *App) {
		app.addLoggerOption(func(_ cfg.GosoConf, logger log.GosoLogger) error {
			return logger.Option(log.WithHandlers(handler...))
		})
	}
}

func WithLoggerHandlersFromConfig(app *App) {
	app.addLoggerOption(func(config cfg.GosoConf, logger log.GosoLogger) error {
		var err error
		var handlers []log.Handler

		if handlers, err = log.NewHandlersFromConfig(config); err != nil {
			return fmt.Errorf("can not create handlers from config: %w", err)
		}

		return logger.Option(log.WithHandlers(handlers...))
	})
}

func WithLoggerMetricHandler(app *App) {
	app.addLoggerOption(func(_ cfg.GosoConf, logger log.GosoLogger) error {
		metricHandler := metric.NewLoggerHandler()

		return logger.Option(log.WithHandlers(metricHandler))
	})
}

func WithLoggerSentryHandler(contextProvider ...log.SentryContextProvider) Option {
	return func(app *App) {
		app.addLoggerOption(func(config cfg.GosoConf, logger log.GosoLogger) error {
			var err error
			var sentryHandler *log.HandlerSentry

			if sentryHandler, err = log.NewHandlerSentry(config); err != nil {
				return fmt.Errorf("can not create logger sentry handler: %w", err)
			}

			for _, provider := range contextProvider {
				if err = provider(config, sentryHandler); err != nil {
					return fmt.Errorf("can not run sentry context provider %T: %w", provider, err)
				}
			}

			return logger.Option(log.WithHandlers(sentryHandler))
		})
	}
}

func WithMetadataServer(app *App) {
	WithModuleFactory("metadata-server", NewMetadataServer)(app)
}

func WithMetrics(app *App) {
	WithModuleFactory("metric-daemon", metric.NewDaemonModule)(app)
	WithModuleFactory("prometheus-metrics-server", metric.NewPrometheusMetricsServerModule)(app)
}

func WithProducerDaemon(app *App) {
	app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
		return kernelPkg.WithModuleMultiFactory(stream.ProducerDaemonFactory)
	})
}

func WithProfiling(app *App) {
	app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
		return kernelPkg.WithModuleMultiFactory(httpserver.ProfilingModuleFactory)
	})
}

func WithSampling(app *App) {
	app.addLoggerOption(func(config cfg.GosoConf, logger log.GosoLogger) error {
		var settings *smpl.Settings
		var err error

		if settings, err = smpl.UnmarshalSettings(config); err != nil {
			return fmt.Errorf("can not unmarshal sampling settings: %w", err)
		}

		return logger.Option(
			log.WithSamplingPassthroughLevel(settings.LogPassthroughLevel),
			log.WithSamplingEnabled(settings.Enabled),
		)
	})

	app.addSetupOption(func(ctx context.Context, config cfg.GosoConf, logger log.GosoLogger) error {
		var enabled bool
		var err error

		if enabled, err = smpl.IsEnabled(config); err != nil {
			return fmt.Errorf("can not determine if sampling is enabled: %w", err)
		}

		if !enabled {
			return nil
		}

		stream.AddDefaultEncodeHandler(smpl.NewMessageWithSamplingEncoder())

		return nil
	})
}

func WithTaskRunner(app *App) {
	app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
		return kernelPkg.WithModuleMultiFactory(taskRunner.Factory)
	})
}

func WithTracing(app *App) {
	app.addLoggerOption(func(_ cfg.GosoConf, logger log.GosoLogger) error {
		tracingHandler := tracing.NewLoggerErrorHandler()

		options := []log.Option{
			log.WithHandlers(tracingHandler),
			log.WithContextFieldsResolver(tracing.ContextTraceFieldsResolver),
		}

		return logger.Option(options...)
	})

	app.addSetupOption(func(ctx context.Context, config cfg.GosoConf, logger log.GosoLogger) error {
		strategy := tracing.NewTraceIdErrorWarningStrategy(logger)
		stream.AddDefaultEncodeHandler(tracing.NewMessageWithTraceEncoder(strategy))

		return nil
	})
}

func WithMiddlewareFactory(factory kernelPkg.MiddlewareFactory, position kernelPkg.Position) Option {
	return func(app *App) {
		app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
			return kernelPkg.WithMiddlewareFactory(factory, position)
		})
	}
}

func WithOtelShutdown(app *App) {
	app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
		return kernelPkg.WithShutdownHandlerFactory(
			func(ctx context.Context, config cfg.Config, logger log.Logger) (kernelPkg.ShutdownHandler, error) {
				return metric.ProvideShutdownHandler(ctx, config, logger)
			},
			func(ctx context.Context, config cfg.Config, logger log.Logger) (kernelPkg.ShutdownHandler, error) {
				return tracing.ProvideShutdownHandler(ctx, config, logger)
			},
		)
	})
}

func WithModuleFactory(name string, moduleFactory kernelPkg.ModuleFactory, opts ...kernelPkg.ModuleOption) Option {
	return func(app *App) {
		app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
			return kernelPkg.WithModuleFactory(name, moduleFactory, opts...)
		})
	}
}

func WithModuleMultiFactory(factory kernelPkg.ModuleMultiFactory) Option {
	return func(app *App) {
		app.addKernelOption(func(config cfg.GosoConf) kernelPkg.Option {
			return kernelPkg.WithModuleMultiFactory(factory)
		})
	}
}

func WithUTCClock(useUTC bool) Option {
	return func(app *App) {
		app.addSetupOption(func(ctx context.Context, config cfg.GosoConf, logger log.GosoLogger) error {
			clock.WithUseUTC(useUTC)

			return nil
		})
	}
}
