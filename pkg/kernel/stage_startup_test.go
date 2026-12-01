package kernel

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/clock"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/stretchr/testify/require"
)

type startupTestModule struct {
	run func(context.Context) error
}

func (m *startupTestModule) Run(ctx context.Context) error { return m.run(ctx) }

func (*startupTestModule) IsHealthy(context.Context) (bool, error) { return false, nil }

func TestStartupDoesNotRunLaterStagesAfterFailureOrStop(t *testing.T) {
	for _, mode := range []string{"error", "timeout", "stop"} {
		t.Run(mode, func(t *testing.T) {
			ctx := appctx.WithContainer(t.Context())
			config := cfg.NewWithInterfaces(cfg.NewMemoryEnvProvider(), map[string]any{})
			require.NoError(t, config.Option(
				cfg.WithConfigSetting("kernel.health_check.timeout", "20ms"),
				cfg.WithConfigSetting("kernel.health_check.wait_interval", "1ms"),
			))
			logger := log.NewLoggerWithInterfaces(clock.NewRealClock(), []log.Handler{})
			var err error
			var laterStarted atomic.Bool
			var ker Kernel
			exitCode := make(chan int, 1)
			ker, err = BuildKernel(ctx, config, logger, []Option{
				WithKillTimeout(time.Second),
				WithExitHandler(func(code int) {
					exitCode <- code
				}),
				WithModuleFactory(
					"service",
					func(context.Context, cfg.Config, log.Logger) (Module, error) {
						return &startupTestModule{run: func(ctx context.Context) error {
							if mode == "error" {
								return fmt.Errorf("service startup failed")
							}

							if mode == "stop" {
								ker.Stop("stop during startup")
							}

							<-ctx.Done()

							return nil
						}}, nil
					},
					[]ModuleOption{
						ModuleStage(StageService),
					}...,
				),
				WithModuleFactory(
					"application",
					func(context.Context, cfg.Config, log.Logger) (Module, error) {
						return NewModuleFunc(func(ctx context.Context) error {
							laterStarted.Store(true)
							<-ctx.Done()

							return nil
						}), nil
					},
					[]ModuleOption{
						ModuleStage(StageApplication),
					}...,
				),
			})
			require.NoError(t, err)
			done := make(chan struct{})
			go func() {
				defer close(done)
				ker.Run()
			}()

			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("kernel did not finish shutting down unstarted stages")
			}

			expected := ExitCodeErr
			if mode == "stop" {
				expected = ExitCodeOk
			}

			require.Equal(t, expected, <-exitCode)
			require.False(t, laterStarted.Load())
		})
	}
}
