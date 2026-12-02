package kernel

import (
	"context"
	"fmt"
	"sync"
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
	run     func(context.Context) error
	healthy func(context.Context) (bool, error)
}

func (m *startupTestModule) Run(ctx context.Context) error { return m.run(ctx) }

func (m *startupTestModule) IsHealthy(ctx context.Context) (bool, error) {
	if m.healthy != nil {
		return m.healthy(ctx)
	}

	return false, nil
}

func TestStartupAfterBackgroundStageCompletion(t *testing.T) {
	for _, mode := range []string{"success", "error", "cancel", "unhealthy"} {
		t.Run(mode, func(t *testing.T) {
			testStartupAfterBackgroundStageCompletion(t, mode)
		})
	}
}

func testStartupAfterBackgroundStageCompletion(t *testing.T, mode string) {
	t.Helper()

	ctx, cancel := context.WithCancel(appctx.WithContainer(t.Context()))
	defer cancel()
	config := cfg.NewWithInterfaces(cfg.NewMemoryEnvProvider(), map[string]any{})
	require.NoError(t, config.Option(
		cfg.WithConfigSetting("kernel.health_check.timeout", "1s"),
		cfg.WithConfigSetting("kernel.health_check.wait_interval", "1ms"),
	))
	logger := log.NewLoggerWithInterfaces(clock.NewRealClock(), []log.Handler{})
	release := make(chan struct{})
	var firstCheck sync.Once
	var healthy atomic.Bool
	var applicationStarted atomic.Bool
	started := make(chan struct{})
	exitCode := make(chan int, 1)
	var service *stage

	ker, err := BuildKernel(ctx, config, logger, []Option{
		WithKillTimeout(time.Second),
		WithExitHandler(func(code int) {
			exitCode <- code
		}),
		WithModuleFactory(
			"service",
			func(context.Context, cfg.Config, log.Logger) (Module, error) {
				return &startupTestModule{
					run: func(context.Context) error {
						<-release
						if mode == "error" {
							return fmt.Errorf("service startup failed")
						}

						if mode == "cancel" {
							cancel()
						}

						healthy.Store(mode != "unhealthy")

						return nil
					},
					healthy: func(context.Context) (bool, error) {
						result := healthy.Load()
						firstCheck.Do(func() {
							close(release)
							// Complete the stage between checking health and waiting for the next check.
							<-service.cfn.Dead()
						})

						return result, nil
					},
				}, nil
			},
			[]ModuleOption{
				ModuleStage(StageService),
				ModuleType(TypeBackground),
			}...,
		),
		WithModuleFactory("application", func(context.Context, cfg.Config, log.Logger) (Module, error) {
			return NewModuleFunc(func(ctx context.Context) error {
				applicationStarted.Store(true)
				close(started)
				<-ctx.Done()

				return nil
			}), nil
		}),
	})
	require.NoError(t, err)
	service = ker.(*kernel).stages[StageService]
	done := make(chan struct{})
	go func() {
		defer close(done)
		ker.Run()
	}()
	defer ker.Stop("test cleanup")

	if mode == "success" {
		select {
		case <-started:
		case <-done:
			t.Fatal("kernel exited before starting the application")
		case <-time.After(2 * time.Second):
			t.Fatal("application did not start")
		}

		select {
		case <-ker.Running():
		case <-time.After(2 * time.Second):
			t.Fatal("kernel did not signal running")
		}

		ker.Stop("application started")
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("kernel did not finish shutting down")
	}

	expectedCode := ExitCodeOk
	if mode == "error" || mode == "unhealthy" {
		expectedCode = ExitCodeErr
	}

	require.Equal(t, expectedCode, <-exitCode)
	require.Equal(t, mode == "success", applicationStarted.Load())
}

func TestStartupDoesNotRunLaterStagesAfterFailureOrStop(t *testing.T) {
	for _, mode := range []string{"error", "timeout", "stop", "cancel-before-run", "cancel-healthy"} {
		t.Run(mode, func(t *testing.T) {
			testStartupDoesNotRunLaterStages(t, mode)
		})
	}
}

func testStartupDoesNotRunLaterStages(t *testing.T, mode string) {
	t.Helper()

	ctx, cancel := context.WithCancel(appctx.WithContainer(t.Context()))
	defer cancel()
	config := cfg.NewWithInterfaces(cfg.NewMemoryEnvProvider(), map[string]any{})
	require.NoError(t, config.Option(
		cfg.WithConfigSetting("kernel.health_check.timeout", "20ms"),
		cfg.WithConfigSetting("kernel.health_check.wait_interval", "1ms"),
	))
	logger := log.NewLoggerWithInterfaces(clock.NewRealClock(), []log.Handler{})
	var err error
	var serviceStarted atomic.Bool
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
				return &startupTestModule{
					run: func(ctx context.Context) error {
						serviceStarted.Store(true)
						if mode == "error" {
							return fmt.Errorf("service startup failed")
						}

						if mode == "stop" {
							ker.Stop("stop during startup")
						}

						<-ctx.Done()

						return nil
					},
					healthy: func(context.Context) (bool, error) {
						if mode == "cancel-healthy" {
							cancel()

							return true, nil
						}

						return false, nil
					},
				}, nil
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

	if mode == "cancel-before-run" {
		cancel()
	}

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
	if mode == "stop" || mode == "cancel-before-run" || mode == "cancel-healthy" {
		expected = ExitCodeOk
	}

	require.Equal(t, expected, <-exitCode)
	require.False(t, laterStarted.Load())

	if mode == "cancel-before-run" {
		require.False(t, serviceStarted.Load())
	}
}
